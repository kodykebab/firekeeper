package controller

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	procedureInterval = 2 * time.Second
	// startTimeout includes the pull of the image and the changes of the app to its data.
	startTimeout = 30 * time.Minute
	// steadyTime is how long a workload without a health check must run.
	steadyTime = 20 * time.Second
	// patience is how long a new container can be unhealthy, because a new version often changes its data first.
	patience = 5 * time.Minute
)

// runProcedures continues each open update, move and conversion, and replaces lost stacks. Every step is in the database, so a restart
// of the controller changes nothing.
func (c *Controller) runProcedures(ctx context.Context) {
	replacer := replacer{Controller: c, startedAt: time.Now(), problems: map[string]string{}}
	for {
		if err := errors.Join(c.advanceUpdates(ctx), c.advanceMoves(ctx), c.advanceConversions(ctx), replacer.run(ctx)); err != nil && ctx.Err() == nil {
			c.log.Error("cannot continue the open work on the stacks", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(procedureInterval):
		}
	}
}

func (c *Controller) advanceUpdates(ctx context.Context) error {
	var open []store.Update
	err := c.store.Read(ctx, func(tx *store.Tx) error {
		updates, err := tx.Updates()
		now := time.Now()
		open = slices.DeleteFunc(updates, func(u store.Update) bool {
			return u.Finished() || u.Step == store.UpdateScheduled && now.Before(u.Window.Starts)
		})
		return err
	})
	if err != nil {
		return err
	}
	var problems []error
	for _, update := range open {
		before := update.Step
		// One transaction for each update, so a problem of one does not stop the others.
		err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return c.advance(tx, &update) })
		if err == nil && update.Step != before {
			c.fleet.allIntentsChanged()
			c.fleet.ring()
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

func isUpdating(tx *store.Tx, stack string) (bool, error) {
	updates, err := tx.Updates()
	return slices.ContainsFunc(updates, func(update store.Update) bool {
		return update.Stack == stack && !update.Finished() && update.Step != store.UpdateScheduled
	}), err
}

func (c *Controller) advance(tx *store.Tx, update *store.Update) error {
	stack, err := tx.Stack(update.Stack)
	if errors.Is(err, store.ErrNotFound) {
		return nil // the update went away with its stack
	}
	if err != nil {
		return err
	}
	node, err := tx.Node(stack.NodeID)
	if err != nil {
		return err
	}
	if update.Step == store.UpdateScheduled {
		// A cancel or a new approval can commit between reading the batch and taking the write lock.
		current, err := tx.Update(update.Stack)
		if err != nil {
			return err
		}
		if current.Step != store.UpdateScheduled || current.Window.ID != update.Window.ID {
			return nil
		}
	}
	if update.Window != nil && (update.Step == store.UpdateScheduled || update.Step == store.UpdateBackup) {
		window := update.Window
		if !time.Now().Before(window.Ends) {
			return finishUpdate(tx, update, node.Name, "the maintenance window closed before deployment. No images changed")
		}
		if window.NodeID != node.ID || window.Architecture != node.Information.Architecture || window.Revision != stack.Revision {
			return finishUpdate(tx, update, node.Name, "the approved stack or platform changed. Review the update again")
		}
		devices, err := tx.Devices()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(devices, func(d store.Device) bool {
			return d.ID == window.DeviceID && d.Approved && (caller{d}).can(store.RoleAdmin, node.ID, stack.Name)
		}) {
			return finishUpdate(tx, update, node.Name, "the approving device no longer administers this stack")
		}
		live := c.fleet.node(node.ID)
		if !live.online() || live.inMaintenance() {
			return nil
		}
		busy, err := hasProcedure(tx, stack.Name)
		if err != nil || busy {
			return err
		}
	}
	if c.checkHold(node) != nil {
		return nil // it continues after the hold
	}
	switch update.Step {
	case store.UpdateScheduled:
		return c.beginUpdate(tx, update, stack, node)
	case store.UpdateBackup:
		return c.afterBackup(tx, update, node)
	case store.UpdateStart:
		return c.afterStart(tx, update, stack, node)
	}
	return afterReturn(tx, update, node)
}

func (c *Controller) beginUpdate(tx *store.Tx, update *store.Update, stack store.Stack, node store.Node) error {
	if len(stack.Volumes) == 0 {
		return c.startNewVersion(tx, update, node)
	}
	if stack.Backup == nil {
		if update.Window != nil {
			return finishUpdate(tx, update, node.Name, "the stack no longer has backups")
		}
		return c.startNewVersion(tx, update, node)
	}
	id, err := addBackupRequest(tx, store.BackupRequest{NodeID: node.ID, Target: stack.Backup.Target, BackupRequest: model.BackupRequest{Action: model.BackupCreate, Stack: stack.Name}}, node.Name)
	if err != nil {
		return err
	}
	update.Step, update.RequestID = store.UpdateBackup, id
	return tx.SaveUpdate(*update)
}

func (c *Controller) afterBackup(tx *store.Tx, update *store.Update, node store.Node) error {
	done, problem, err := requestResult(tx, update.RequestID)
	if err != nil || !done {
		return err
	}
	if problem != "" {
		return finishUpdate(tx, update, node.Name, "the backup failed, so nothing changed: "+problem)
	}
	if update.BackupID, err = newestBackup(tx, update.Stack); err != nil {
		return err
	}
	if update.BackupID == "" {
		return finishUpdate(tx, update, node.Name, "the backup is not in the list, so nothing changed")
	}
	return c.startNewVersion(tx, update, node)
}

// startNewVersion sets the new images, unless somebody changed the old ones in the meantime.
func (c *Controller) startNewVersion(tx *store.Tx, update *store.Update, node store.Node) error {
	intents, err := intentsOf(tx, update.Stack)
	if err != nil {
		return err
	}
	for name, workload := range update.Workloads {
		intent, found := intents[name]
		if !found || !registryWorkload(intent) || intent.Container.Image != workload.Old || intent.Desired == model.DesiredRemoved ||
			workload.Access != nil && !reflect.DeepEqual(intent.Container.Access(), workload.Access.Old) {
			return finishUpdate(tx, update, node.Name, "somebody changed "+name+" at the same time, so nothing changed")
		}
	}
	if err := checkNewVersion(tx, *update, node); errors.Is(err, store.ErrInvalid) {
		return finishUpdate(tx, update, node.Name, err.Error()+", so nothing changed")
	} else if err != nil {
		return err
	}
	for name, workload := range update.Workloads {
		access := intents[name].Container.Access()
		if workload.Access != nil {
			access = workload.Access.New
		}
		if _, err := (deployService{c}).setVersion(tx, node, intents[name], intents[name].Generation, workload.New, access, "update"); err != nil {
			return err
		}
		workload.Generation = intents[name].Generation + 1
		update.Workloads[name] = workload
	}
	update.Step, update.RequestID = store.UpdateStart, ""
	return tx.SaveUpdate(*update)
}

// checkNewVersion reports a new port that another workload of the node uses, or that does not fit the settings of the user.
func checkNewVersion(tx *store.Tx, update store.Update, node store.Node) error {
	saved, err := tx.NodeWorkloads(node.ID)
	if err != nil {
		return err
	}
	var together []model.Intent
	for _, workload := range saved {
		intent := workload.Intent
		if updated := update.Workloads[intent.Name]; intent.Stack == update.Stack && updated.Access != nil {
			intent = withVersion(intent, updated.New, updated.Access.New)
			if err := intent.Validate(); err != nil {
				return invalid("the new version does not fit your changes: %v", err)
			}
		}
		if intent.Desired != model.DesiredRemoved {
			together = append(together, intent)
		}
	}
	return checkPorts(together)
}

// afterStart waits until each new container is healthy.
func (c *Controller) afterStart(tx *store.Tx, update *store.Update, stack store.Stack, node store.Node) error {
	workloads, err := tx.Workloads(update.Stack)
	if err != nil {
		return err
	}
	ready, problem := true, ""
	for name, updated := range update.Workloads {
		index := slices.IndexFunc(workloads, func(workload store.Workload) bool { return workload.Intent.Name == name })
		if index < 0 || workloads[index].Intent.Generation != updated.Generation {
			return finishUpdate(tx, update, node.Name, "somebody changed "+name+" during the update. Check that the app works")
		}
		steady, failure := startState(workloads[index])
		ready = ready && steady
		if failure != "" {
			problem = name + ": " + failure
		}
	}
	if !ready && problem == "" && time.Since(update.ChangedAt) > startTimeout {
		problem = "the new version was not healthy after " + model.Duration(startTimeout).String()
	}
	switch {
	case problem != "":
		return c.returnToOldVersion(tx, update, stack, node, problem)
	case ready:
		return finishUpdate(tx, update, node.Name, "")
	}
	return nil
}

// startState reports whether the new container works, or why it cannot.
func startState(workload store.Workload) (steady bool, failure string) {
	intent, status := workload.Intent, workload.Status
	switch {
	case intent.Desired != model.DesiredRunning:
		return true, ""
	case status.ObservedGeneration != intent.Generation:
		return false, ""
	case status.Blocked, status.Reason == model.ReasonImageUnavailable:
		return false, string(status.Reason) + " " + status.Detail
	case !status.Converged:
		return false, ""
	case intent.Task != nil:
		return true, ""
	case status.Health == model.HealthUnhealthy && time.Since(status.Instance.StartedAt) > patience:
		return false, "it is still not healthy after " + model.Duration(patience).String()
	case intent.Health != nil:
		return status.Health == model.HealthHealthy, ""
	}
	return time.Since(status.Instance.StartedAt) > steadyTime, ""
}

func (c *Controller) returnToOldVersion(tx *store.Tx, update *store.Update, stack store.Stack, node store.Node, problem string) error {
	intents, err := intentsOf(tx, update.Stack)
	if err != nil {
		return err
	}
	for name, workload := range update.Workloads {
		access := intents[name].Container.Access()
		if workload.Access != nil {
			access = workload.Access.Old
		}
		if _, err := (deployService{c}).setVersion(tx, node, intents[name], workload.Generation, workload.Old, access, "return to the old version"); err != nil {
			return err
		}
	}
	update.Step, update.Error = store.UpdateReturn, problem
	if update.BackupID != "" {
		wanted, err := restoreRequest(tx, stack, update.BackupID)
		if err != nil {
			return finishUpdate(tx, update, node.Name, problem+". The old version is back, but its data is not: "+err.Error())
		}
		wanted.Stack, wanted.NodeID = stack.Name, node.ID
		if update.RequestID, err = addBackupRequest(tx, wanted, node.Name); err != nil {
			return err
		}
	}
	return tx.SaveUpdate(*update)
}

func afterReturn(tx *store.Tx, update *store.Update, node store.Node) error {
	if update.RequestID == "" {
		return finishUpdate(tx, update, node.Name, update.Error+". The old version is back. There is no backup of its data")
	}
	done, problem, err := requestResult(tx, update.RequestID)
	if err != nil || !done {
		return err
	}
	if problem != "" {
		return finishUpdate(tx, update, node.Name, update.Error+". The old version is back, but its data is not: "+problem)
	}
	return finishUpdate(tx, update, node.Name, update.Error+". The old version and its data are back")
}

func finishUpdate(tx *store.Tx, update *store.Update, node, problem string) error {
	event := store.Event{Kind: "app.updated", Node: node, Stack: update.Stack, Message: update.App + " has the version " + update.To}
	update.Step, update.Error, update.RequestID = store.UpdateSuccess, problem, ""
	if problem != "" {
		update.Step = store.UpdateFailure
		event = store.Event{Kind: "app.update-failed", Node: node, Stack: update.Stack, Severity: store.SeverityError,
			Message: "the update of " + update.App + " to " + update.To + " failed. " + problem}
	}
	title := "Update complete"
	if problem != "" {
		title = "Update failed"
	}
	return errors.Join(tx.SaveUpdate(*update), recordUpdate(tx, event, title))
}

// An update is a transition. Queue it with the saved result so retries cannot publish it twice.
func recordUpdate(tx *store.Tx, event store.Event, title string) error {
	if err := tx.AddEvent(event); err != nil {
		return err
	}
	channels, err := tx.Channels()
	if err != nil {
		return err
	}
	f := finding{category: "updates", warning: event.Severity != store.SeverityError, problem: model.Problem{Stack: event.Stack}}
	messages := map[string]*model.Message{}
	for _, channel := range channels {
		if f.matches(channel.Filter) {
			messages[channel.Name] = &model.Message{Title: title + " for " + event.Stack, Text: event.Message}
		}
	}
	return tx.AddMessages(messages)
}

// requestResult returns the end of a backup or a restore.
func requestResult(tx *store.Tx, id string) (done bool, problem string, err error) {
	requests, err := tx.BackupRequests()
	if err != nil {
		return false, "", err
	}
	index := slices.IndexFunc(requests, func(request store.BackupRequest) bool { return request.ID == id })
	if index < 0 {
		return true, "its result is not known, because another request for the stack followed", nil
	}
	return !requests[index].FinishedAt.IsZero(), requests[index].Error, nil
}

func newestBackup(tx *store.Tx, stack string) (string, error) {
	repositories, err := tx.BackupRepositories()
	var newest model.Backup
	for _, repository := range repositories {
		for _, backup := range repository.Status.Backups {
			if repository.Stack == stack && backup.At.After(newest.At) {
				newest = backup
			}
		}
	}
	return newest.ID, err
}

func intentsOf(tx *store.Tx, stack string) (map[string]model.Intent, error) {
	workloads, err := tx.Workloads(stack)
	intents := map[string]model.Intent{}
	for _, workload := range workloads {
		intents[workload.Intent.Name] = workload.Intent
	}
	return intents, err
}
