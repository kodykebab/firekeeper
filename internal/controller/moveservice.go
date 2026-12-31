package controller

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

var moveStates = map[store.MoveStep]pb.MoveState{
	store.MoveBackup:     pb.MoveState_MOVE_STATE_BACKING_UP,
	store.MoveStop:       pb.MoveState_MOVE_STATE_STOPPING,
	store.MoveLastBackup: pb.MoveState_MOVE_STATE_COPYING,
	store.MoveRestore:    pb.MoveState_MOVE_STATE_COPYING,
	store.MoveStart:      pb.MoveState_MOVE_STATE_STARTING,
	store.MoveReturn:     pb.MoveState_MOVE_STATE_RETURNING,
	store.MoveSuccess:    pb.MoveState_MOVE_STATE_SUCCEEDED,
	store.MoveFailure:    pb.MoveState_MOVE_STATE_FAILED,
}

func (s stackService) PlanMove(ctx context.Context, request *connect.Request[pb.PlanMoveRequest]) (*connect.Response[pb.PlanMoveResponse], error) {
	response := &pb.PlanMoveResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		move, stack, warnings, err := s.newMove(ctx, tx, request.Msg.GetStack(), request.Msg.GetNode())
		if err != nil {
			return err
		}
		from, err := tx.Node(move.From)
		if err != nil {
			return err
		}
		response.From, response.Revision, response.Warnings = from.Name, stack.Revision, warnings
		for _, volume := range move.Volumes {
			response.Volumes = append(response.Volumes, &pb.Volume{Name: volume.Name, Directory: volume.Directory, FilesystemUuid: volume.FilesystemUUID})
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func (s stackService) StartMove(ctx context.Context, request *connect.Request[pb.StartMoveRequest]) (*connect.Response[pb.StartMoveResponse], error) {
	response := &pb.StartMoveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		move, stack, _, err := s.newMove(ctx, tx, request.Msg.GetStack(), request.Msg.GetNode())
		if err != nil {
			return nil, err
		}
		return beginMove(tx, move, stack, request.Msg.GetRevision(), request.Msg.GetNode())
	})
	if err == nil {
		s.fleet.allIntentsChanged()
	}
	return connect.NewResponse(response), err
}

func beginMove(tx *store.Tx, move store.Move, stack store.Stack, revision uint64, node string) ([]string, error) {
	if err := tx.TouchStack(stack.Name, revision); err != nil {
		return nil, err
	}
	message := "the stack moves to " + node
	if err := tx.AddEvent(store.Event{Kind: "stack.move", Stack: stack.Name, Message: message}); err != nil {
		return nil, err
	}
	if len(move.Volumes) == 0 {
		return []string{move.From}, stopOldNode(tx, &move)
	}
	move.Step = store.MoveBackup
	var err error
	move.RequestID, err = addBackupRequest(tx, store.BackupRequest{
		NodeID: move.From, Target: stack.Backup.Target, BackupRequest: model.BackupRequest{Action: model.BackupCreate, Stack: stack.Name},
	}, "of the stack")
	return []string{move.From}, errors.Join(err, tx.SaveMove(move))
}

// newMove checks everything that is known before the move.
func (s stackService) newMove(ctx context.Context, tx *store.Tx, name, nodeName string) (move store.Move, stack store.Stack, warnings []string, err error) {
	stack, from, workloads, err := s.stack(ctx, tx, name, store.RoleAdmin)
	if err != nil {
		return move, stack, nil, err
	}
	to, err := tx.Node(nodeName)
	if errors.Is(err, store.ErrNotFound) {
		return move, stack, nil, invalid("the node %q does not exist", nodeName)
	}
	if err != nil {
		return move, stack, nil, err
	}
	if err := callerOf(ctx).require(store.RoleAdmin, to.ID, ""); err != nil {
		return move, stack, nil, err
	}
	if s.fleet.node(from.ID).inMaintenance() || s.fleet.node(to.ID).inMaintenance() {
		return move, stack, nil, invalid("a node is in maintenance")
	}
	if to.ID == from.ID {
		return move, stack, nil, invalid("the stack %s already runs on %s", name, to.Name)
	}
	for _, node := range []store.Node{from, to} {
		if err := s.checkHold(node); err != nil {
			return move, stack, nil, err
		}
		if !node.Approved || !s.fleet.node(node.ID).online() {
			return move, stack, nil, invalid("the node %s is not online, and a move needs both nodes", node.Name)
		}
	}
	updating, err := isUpdating(tx, name)
	if err != nil {
		return move, stack, nil, err
	}
	if updating {
		return move, stack, nil, invalid("an app of the stack %s is being updated", name)
	}
	move = store.Move{Stack: name, From: from.ID, To: to.ID, OldVolumes: stack.Volumes}
	for _, workload := range workloads {
		if err := checkMovable(workload.Intent, from, to); err != nil {
			return move, stack, nil, err
		}
		workload.Intent.ForceStop, workload.Intent.ResolveOperation = false, ""
		move.Workloads = append(move.Workloads, workload.Intent)
	}
	if move.Volumes, err = newPlaces(stack, to); err != nil {
		return move, stack, nil, err
	}
	if move.Manifest, err = exportStack(stack, from, workloads); err != nil {
		return move, stack, nil, err
	}
	plan, err := s.planMove(ctx, tx, stack, move.Workloads, to)
	return move, stack, plan.warnings, err
}

func checkMovable(intent model.Intent, from, to store.Node) error {
	name := intent.Stack + "/" + intent.Name
	switch {
	case intent.Desired == model.DesiredRemoved:
		return invalid("%s is still being removed", name)
	case intent.IsVM():
		return invalid("%s is a VM, and only containers can move", name)
	case intent.TakesOver():
		return invalid("%s is an existing container, which stays on its node", name)
	case intent.Container.Build != nil && from.Information.Architecture != to.Information.Architecture:
		return invalid("%s was built for the processor %s, and %s has %s", name, from.Information.Architecture, to.Name, to.Information.Architecture)
	}
	return nil
}

// newPlaces returns the volumes of the stack on another node, whose agent creates them.
func newPlaces(stack store.Stack, to store.Node) (volumes []model.Volume, err error) {
	if len(stack.Volumes) == 0 {
		return nil, nil
	}
	if slices.ContainsFunc(stack.Volumes, func(volume model.Volume) bool { return volume.Preview }) {
		return nil, invalid("the stack %s is a preview with volumes, which stays on its node", stack.Name)
	}
	if stack.Backup == nil {
		return nil, invalid("the data moves through a backup, and the stack %s has none. Add `backup` to its manifest first", stack.Name)
	}
	name, loc := storageLocation(to, stack.Placement)
	if loc.Directory == "" && name != "default" {
		return nil, invalid("the node %s has no available storage location %s", to.Name, name)
	}
	if loc.Directory == "" {
		return nil, invalid("the node %s cannot create volumes, because its agent is too old or its disk has no UUID", to.Name)
	}
	for _, volume := range stack.Volumes {
		volumes = append(volumes, model.Volume{
			Name: volume.Name, Directory: path.Join(loc.Directory, stack.Name, volume.Name), FilesystemUUID: loc.Filesystem, Managed: true,
		})
	}
	return volumes, nil
}

// planMove checks a stack against everything else on its new node.
func (c *Controller) planMove(ctx context.Context, tx *store.Tx, stack store.Stack, workloads []model.Intent, to store.Node) (stackPlan, error) {
	if err := checkLabels(stack.Placement, to); err != nil {
		return stackPlan{}, err
	}
	plan := stackPlan{rules: stack.Placement, name: stack.Name, node: to, backup: stack.Backup, cloudflare: c.publicNames.status.Load()}
	for _, intent := range workloads {
		plan.changes = append(plan.changes, plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_UPDATE, intent: intent})
		for _, port := range intent.Container.Ports {
			plan.warnings = append(plan.warnings, fmt.Sprintf("the port %d of %s then has the address of %s", port.Host, intent.Name, to.Name))
		}
	}
	if stack.Backup != nil && len(stack.Backup.Exclude) > 0 {
		plan.warnings = append(plan.warnings, "the backups leave out "+strings.Join(stack.Backup.Exclude, " and ")+", so it does not move")
	}
	if err := plan.check(tx); err != nil {
		return stackPlan{}, err
	}
	err := c.checkMemory(ctx, tx, &plan)
	return plan, err
}

func moveView(tx *store.Tx, stack string) (*pb.Move, error) {
	move, err := tx.Move(stack)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	view := &pb.Move{State: moveStates[move.Step], Error: move.Error, ChangedAt: wire.FromTime(move.ChangedAt)}
	for id, name := range map[string]*string{move.From: &view.From, move.To: &view.To} {
		// A node can go away after the move.
		if node, err := tx.Node(id); err == nil {
			*name = node.Name
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if move.Step == store.MoveSuccess {
		for _, volume := range move.OldVolumes {
			view.OldDirectories = append(view.OldDirectories, volume.Place())
		}
	}
	return view, nil
}
