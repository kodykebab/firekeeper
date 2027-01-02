package controller

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// isConverting reports whether new containers are taking the place of the existing ones. Nobody else changes the stack then.
func isConverting(tx *store.Tx, stack string) (bool, error) {
	conversion, err := tx.Conversion(stack)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return !conversion.Finished(), err
}

func (c *Controller) advanceConversions(ctx context.Context) error {
	var open []store.Conversion
	err := c.store.Read(ctx, func(tx *store.Tx) error {
		conversions, err := tx.Conversions()
		open = slices.DeleteFunc(conversions, store.Conversion.Finished)
		return err
	})
	if err != nil {
		return err
	}
	var problems []error
	for _, conversion := range open {
		before := conversion.Step
		err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return c.advanceConversion(tx, &conversion) })
		if err == nil && conversion.Step != before {
			c.fleet.allIntentsChanged()
			c.fleet.ring()
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

func (c *Controller) advanceConversion(tx *store.Tx, conversion *store.Conversion) error {
	stack, err := tx.Stack(conversion.Stack)
	if err != nil {
		return err
	}
	node, err := tx.Node(stack.NodeID)
	if err != nil || c.checkHold(node) != nil {
		return err // it continues after the hold
	}
	workloads, err := convertedWorkloads(tx, *conversion)
	if err != nil {
		return err
	}
	settled, blocked := settledState(workloads)
	switch conversion.Step {
	case store.ConversionPrepare:
		return c.afterPrepare(tx, conversion, stack, node, workloads, blocked)
	case store.ConversionBackup:
		done, problem, err := requestResult(tx, conversion.RequestID)
		if err != nil || !done {
			return err
		}
		if problem != "" {
			return startOldContainers(tx, conversion, stack, node, "The backup failed, so nothing changed: "+problem)
		}
		return stopOldContainers(tx, conversion)
	case store.ConversionStop:
		switch {
		case blocked != "":
			return startOldContainers(tx, conversion, stack, node, "An old container did not stop: "+blocked+". The old containers run again")
		case settled:
			return startNewContainers(tx, conversion, stack)
		}
		return nil
	case store.ConversionStart:
		// Saved observations can outlive the session or become stale during the startup window.
		for index, workload := range workloads {
			live, fresh, _ := c.fleet.observed(node.ID, workload.Intent.WorkloadID)
			if !fresh || live.status.ObservedGeneration != workload.Intent.Generation {
				return nil
			}
			workloads[index].Status = live.status
		}
		return afterNewStart(tx, conversion, node, workloads)
	}
	if !settled {
		return nil
	}
	return startOldContainers(tx, conversion, stack, node, conversion.Error)
}

// afterPrepare starts the backup. The node knows now which containers it must freeze for it.
func (c *Controller) afterPrepare(tx *store.Tx, conversion *store.Conversion, stack store.Stack, node store.Node, workloads []store.Workload, blocked string) error {
	if slices.ContainsFunc(workloads, isUnseen) {
		return nil
	}
	if blocked != "" {
		return startOldContainers(tx, conversion, stack, node, "The backup cannot start, so nothing changed: "+blocked)
	}
	stack.Volumes, stack.Backup = conversion.Volumes, conversion.Backup
	err := errors.Join(tx.SaveStack(stack, stack.Revision), c.addBackupRepository(tx, stack.Name, stack.Backup.Target))
	if err != nil {
		return err
	}
	conversion.RequestID, err = addBackupRequest(tx, store.BackupRequest{
		NodeID: node.ID, Target: stack.Backup.Target, BackupRequest: model.BackupRequest{Action: model.BackupCreate, Stack: stack.Name},
	}, node.Name)
	conversion.Step = store.ConversionBackup
	return errors.Join(err, tx.SaveConversion(*conversion))
}

func stopOldContainers(tx *store.Tx, conversion *store.Conversion) error {
	conversion.Step, conversion.RequestID = store.ConversionStop, ""
	return errors.Join(tx.SaveConversion(*conversion), saveConverted(tx, *conversion, conversion.Old, model.DesiredStopped))
}

func startNewContainers(tx *store.Tx, conversion *store.Conversion, stack store.Stack) error {
	stack.Volumes, stack.Backup = conversion.Volumes, conversion.Backup
	conversion.Step = store.ConversionStart
	return errors.Join(tx.SaveStack(stack, stack.Revision), tx.SaveConversion(*conversion), saveConverted(tx, *conversion, conversion.New, ""))
}

func afterNewStart(tx *store.Tx, conversion *store.Conversion, node store.Node, workloads []store.Workload) error {
	ready, problem := true, ""
	for _, workload := range workloads {
		steady, failure := startState(workload)
		ready = ready && steady
		if failure != "" {
			problem = workload.Intent.Name + ": " + failure
		}
	}
	if !ready && problem == "" && time.Since(conversion.ChangedAt) > startTimeout {
		problem = "the new containers were not healthy after " + model.Duration(startTimeout).String()
	}
	switch {
	case problem != "":
		return removeNewContainers(tx, conversion, "The new containers do not work. "+problem+". The old containers run again")
	case ready:
		conversion.Step = store.ConversionSuccess
		return errors.Join(tx.SaveConversion(*conversion), tx.AddEvent(store.Event{
			Kind: "stack.converted", Node: node.Name, Stack: conversion.Stack, Message: "containers of Firekeeper took the place of the existing ones",
		}))
	}
	return nil
}

// removeNewContainers begins the way back. An empty problem means that a person wants it.
func removeNewContainers(tx *store.Tx, conversion *store.Conversion, problem string) error {
	conversion.Step, conversion.Error = store.ConversionReturn, problem
	return errors.Join(tx.SaveConversion(*conversion), saveConverted(tx, *conversion, conversion.New, model.DesiredRemoved))
}

// startOldContainers ends the conversion when no new container is left. The old ones continue with the present data.
func startOldContainers(tx *store.Tx, conversion *store.Conversion, stack store.Stack, node store.Node, problem string) error {
	stack.Volumes, stack.Backup = conversion.OldVolumes, nil // a stack with existing containers has no backups
	event := store.Event{Kind: "stack.returned", Node: node.Name, Stack: stack.Name, Message: "the existing containers are back"}
	conversion.Step, conversion.Error, conversion.RequestID = store.ConversionUndone, problem, ""
	if problem != "" {
		conversion.Step = store.ConversionFailure
		event.Kind, event.Severity, event.Message = "stack.conversion-failed", store.SeverityError, problem
	}
	return errors.Join(tx.SaveStack(stack, stack.Revision), saveConverted(tx, *conversion, conversion.Old, ""), tx.SaveConversion(*conversion), tx.AddEvent(event))
}

// saveConverted gives the workloads of the conversion their next generation. An empty state keeps the one of each intent.
func saveConverted(tx *store.Tx, conversion store.Conversion, intents []model.Intent, desired model.DesiredState) error {
	present, err := intentsOf(tx, conversion.Stack)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		intent.Generation = present[intent.Name].Generation
		intent.NextGeneration()
		if desired != "" {
			intent.Desired = desired
		}
		if _, err := tx.SaveIntent(intent, "convert"); err != nil {
			return err
		}
	}
	return nil
}

func convertedWorkloads(tx *store.Tx, conversion store.Conversion) ([]store.Workload, error) {
	workloads, err := tx.Workloads(conversion.Stack)
	return slices.DeleteFunc(workloads, func(workload store.Workload) bool {
		return !slices.ContainsFunc(conversion.Old, func(intent model.Intent) bool { return intent.WorkloadID == workload.Intent.WorkloadID })
	}), err
}

// isUnseen reports whether the node did not confirm the present intent yet.
func isUnseen(workload store.Workload) bool {
	return workload.Status.ObservedGeneration != workload.Intent.Generation
}

// settledState reports whether the node reached every wanted state, or why it cannot.
func settledState(workloads []store.Workload) (settled bool, blocked string) {
	settled = true
	for _, workload := range workloads {
		if isUnseen(workload) || !workload.Status.Converged {
			settled = false
		}
		if !isUnseen(workload) && workload.Status.Blocked {
			blocked = workload.Intent.Name + ": " + string(workload.Status.Reason) + " " + workload.Status.Detail
		}
	}
	return settled, blocked
}
