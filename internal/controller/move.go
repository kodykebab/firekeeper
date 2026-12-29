package controller

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// restorePatience is how long the new node can be silent before the stack starts again on the old one.
const restorePatience = 10 * time.Minute

// isMoving reports whether a stack is between two nodes. Nobody else changes it then.
func isMoving(tx *store.Tx, stack string) (bool, error) {
	move, err := tx.Move(stack)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return !move.Finished(), err
}

// hasProcedure reports whether the controller itself changes the stack now, step by step.
func hasProcedure(tx *store.Tx, stack string) (bool, error) {
	err := checkProcedures(tx, stack)
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return true, nil
	}
	return false, err
}

// checkProcedures refuses a change by anybody else.
func checkProcedures(tx *store.Tx, stack string) error {
	moving, err := isMoving(tx, stack)
	if err != nil {
		return err
	}
	if moving {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("the stack "+stack+" is moving to another node. Wait until it is there"))
	}
	converting, err := isConverting(tx, stack)
	if err == nil && converting {
		err = connect.NewError(connect.CodeFailedPrecondition, errors.New("the stack "+stack+" gets new containers in the place of its existing ones. Wait until they run"))
	}
	return err
}

func (c *Controller) advanceMoves(ctx context.Context) error {
	var open []store.Move
	err := c.store.Read(ctx, func(tx *store.Tx) error {
		moves, err := tx.Moves()
		open = slices.DeleteFunc(moves, store.Move.Finished)
		return err
	})
	if err != nil {
		return err
	}
	var problems []error
	for _, move := range open {
		before := move.Step
		err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return c.advanceMove(ctx, tx, &move) })
		if err == nil && move.Step != before {
			c.fleet.allIntentsChanged()
			c.fleet.ring()
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

func (c *Controller) advanceMove(ctx context.Context, tx *store.Tx, move *store.Move) error {
	stack, err := tx.Stack(move.Stack)
	if err != nil {
		return err
	}
	from, err := tx.Node(move.From)
	if err != nil {
		return err
	}
	to, err := tx.Node(move.To)
	if err != nil {
		return err
	}
	if c.checkHold(from) != nil || c.checkHold(to) != nil {
		return nil // it continues after the hold
	}
	switch move.Step {
	case store.MoveBackup:
		done, problem, err := requestResult(tx, move.RequestID)
		if err != nil || !done {
			return err
		}
		if problem != "" {
			return finishMove(tx, move, from, "the backup failed, so nothing changed: "+problem)
		}
		return stopOldNode(tx, move)
	case store.MoveStop:
		return c.afterStop(ctx, tx, move, stack, from, to)
	case store.MoveLastBackup:
		return afterLastBackup(tx, move, stack, from, to)
	case store.MoveRestore:
		return c.afterRestore(ctx, tx, move, stack, from, to)
	case store.MoveStart:
		return afterMovedStart(tx, move, to)
	}
	if gone, err := containersGone(tx, move.Stack); err != nil || !gone {
		return err
	}
	return returnToOldNode(tx, move, stack, from, move.Error)
}

func stopOldNode(tx *store.Tx, move *store.Move) error {
	move.Step, move.RequestID = store.MoveStop, ""
	return errors.Join(deleteContainers(tx, move.Stack), tx.SaveMove(*move))
}

func (c *Controller) afterStop(ctx context.Context, tx *store.Tx, move *store.Move, stack store.Stack, from, to store.Node) error {
	gone, err := containersGone(tx, move.Stack)
	if err != nil || !gone {
		return err
	}
	if len(move.Volumes) == 0 {
		return c.startOnNewNode(ctx, tx, move, stack, from, to)
	}
	move.RequestID, err = addBackupRequest(tx, store.BackupRequest{
		NodeID: from.ID, Target: stack.Backup.Target, BackupRequest: model.BackupRequest{Action: model.BackupCreate, Stack: stack.Name},
	}, from.Name)
	move.Step = store.MoveLastBackup
	return errors.Join(err, tx.SaveMove(*move))
}

func afterLastBackup(tx *store.Tx, move *store.Move, stack store.Stack, from, to store.Node) error {
	done, problem, err := requestResult(tx, move.RequestID)
	if err != nil || !done {
		return err
	}
	if problem != "" {
		return returnToOldNode(tx, move, stack, from, "the last backup failed: "+problem)
	}
	id, err := newestBackup(tx, stack.Name)
	if err != nil {
		return err
	}
	wanted, err := restoreRequest(tx, store.Stack{Name: stack.Name, Volumes: move.Volumes}, id)
	if err != nil {
		return returnToOldNode(tx, move, stack, from, "the last backup cannot be used: "+err.Error())
	}
	wanted.Stack, wanted.NodeID = stack.Name, to.ID
	move.RequestID, err = addBackupRequest(tx, wanted, to.Name)
	move.Step = store.MoveRestore
	return errors.Join(err, tx.SaveMove(*move))
}

func (c *Controller) afterRestore(ctx context.Context, tx *store.Tx, move *store.Move, stack store.Stack, from, to store.Node) error {
	done, problem, err := requestResult(tx, move.RequestID)
	if err != nil {
		return err
	}
	if state := c.fleet.node(to.ID); !done && time.Since(move.ChangedAt) > restorePatience && (!state.heard || state.heartbeatAge > restorePatience) {
		// The apps never ran there, so they can start on the old node.
		done, problem = true, "the node "+to.Name+" is offline"
		if err := tx.FinishBackupRequest(move.RequestID, to.ID, problem); err != nil {
			return err
		}
	}
	switch {
	case !done:
		return nil
	case problem != "":
		return returnToOldNode(tx, move, stack, from, "the data did not arrive: "+problem)
	}
	return c.startOnNewNode(ctx, tx, move, stack, from, to)
}

func (c *Controller) startOnNewNode(ctx context.Context, tx *store.Tx, move *store.Move, stack store.Stack, from, to store.Node) error {
	// Somebody can have used a port or the memory of the node since the start of the move.
	if _, err := c.planMove(ctx, tx, stack, move.Workloads, to); err != nil {
		return returnToOldNode(tx, move, stack, from, err.Error())
	}
	move.Step, move.RequestID = store.MoveStart, ""
	return errors.Join(placeStack(tx, move, stack, to.ID, move.Volumes), tx.SaveMove(*move))
}

func afterMovedStart(tx *store.Tx, move *store.Move, to store.Node) error {
	workloads, err := tx.Workloads(move.Stack)
	if err != nil {
		return err
	}
	ready, problem := true, ""
	for _, workload := range workloads {
		steady, failure := startState(workload)
		ready = ready && steady
		if failure != "" {
			problem = workload.Intent.Name + ": " + failure
		}
	}
	if !ready && problem == "" && time.Since(move.ChangedAt) > startTimeout {
		problem = "the apps were not healthy after " + model.Duration(startTimeout).String()
	}
	switch {
	case problem != "":
		move.Step, move.Error = store.MoveReturn, problem
		return errors.Join(deleteContainers(tx, move.Stack), tx.SaveMove(*move))
	case ready:
		return finishMove(tx, move, to, "")
	}
	return nil
}

func returnToOldNode(tx *store.Tx, move *store.Move, stack store.Stack, from store.Node, problem string) error {
	return errors.Join(placeStack(tx, move, stack, from.ID, move.OldVolumes), finishMove(tx, move, from, problem+". The stack is back on "+from.Name))
}

// placeStack gives a stack without containers to a node, with the workloads from before the move.
func placeStack(tx *store.Tx, move *store.Move, stack store.Stack, nodeID string, volumes []model.Volume) error {
	present, err := intentsOf(tx, stack.Name)
	if err != nil {
		return err
	}
	stack.NodeID, stack.Volumes = nodeID, volumes
	if err := tx.SaveStack(stack, stack.Revision); err != nil {
		return err
	}
	for _, intent := range placeWorkloads(move.Workloads, volumes) {
		intent.Generation = present[intent.Name].Generation
		intent.NextGeneration()
		if _, err := tx.SaveIntent(intent, "move"); err != nil {
			return err
		}
	}
	return nil
}

// placeWorkloads replaces the volumes by those with the same name.
func placeWorkloads(workloads []model.Intent, volumes []model.Volume) []model.Intent {
	placed := slices.Clone(workloads)
	for index := range placed {
		placed[index].Volumes = slices.Clone(placed[index].Volumes)
		for position, volume := range placed[index].Volumes {
			same := slices.IndexFunc(volumes, func(other model.Volume) bool { return other.Name == volume.Name })
			placed[index].Volumes[position] = volumes[same]
		}
	}
	return placed
}

func deleteContainers(tx *store.Tx, stack string) error {
	intents, err := intentsOf(tx, stack)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		intent.NextGeneration()
		intent.Desired, intent.ForceStop, intent.ResolveOperation = model.DesiredRemoved, false, ""
		if _, err := tx.SaveIntent(intent, "remove"); err != nil {
			return err
		}
	}
	return nil
}

// containersGone reports whether the node of the stack confirmed that no container is left.
func containersGone(tx *store.Tx, stack string) (bool, error) {
	workloads, err := tx.Workloads(stack)
	return !slices.ContainsFunc(workloads, func(workload store.Workload) bool {
		return workload.Status.ObservedGeneration != workload.Intent.Generation || !workload.Status.Converged
	}), err
}

func finishMove(tx *store.Tx, move *store.Move, node store.Node, problem string) error {
	event := store.Event{Kind: "stack.moved", Node: node.Name, Stack: move.Stack, Message: "the stack runs on " + node.Name + " now"}
	move.Step, move.Error, move.RequestID = store.MoveSuccess, problem, ""
	if problem != "" {
		move.Step = store.MoveFailure
		event.Kind, event.Severity, event.Message = "stack.move-failed", store.SeverityError, "the move failed. "+problem
	}
	return errors.Join(tx.SaveMove(*move), tx.AddEvent(event))
}
