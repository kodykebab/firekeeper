package controller

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// settingsTimeout is below the time that a client waits for its answer.
	settingsTimeout = 12 * time.Second
	// settingsStreams leaves some of the streams of an agent to the people who read logs.
	settingsStreams     = 2
	maximumSettingsSize = 1 << 20
)

var conversionStates = map[store.ConversionStep]pb.ConversionState{
	store.ConversionPrepare: pb.ConversionState_CONVERSION_STATE_BACKING_UP,
	store.ConversionBackup:  pb.ConversionState_CONVERSION_STATE_BACKING_UP,
	store.ConversionStop:    pb.ConversionState_CONVERSION_STATE_STOPPING,
	store.ConversionStart:   pb.ConversionState_CONVERSION_STATE_STARTING,
	store.ConversionReturn:  pb.ConversionState_CONVERSION_STATE_RETURNING,
	store.ConversionSuccess: pb.ConversionState_CONVERSION_STATE_SUCCEEDED,
	store.ConversionFailure: pb.ConversionState_CONVERSION_STATE_FAILED,
	store.ConversionUndone:  pb.ConversionState_CONVERSION_STATE_UNDONE,
}

func (s stackService) PlanConversion(ctx context.Context, request *connect.Request[pb.PlanConversionRequest]) (*connect.Response[pb.PlanConversionResponse], error) {
	settings, err := s.readSettings(ctx, request.Msg.GetStack())
	if err != nil {
		return nil, err
	}
	response := &pb.PlanConversionResponse{}
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		plan, err := s.newConversion(ctx, tx, request.Msg.GetStack(), request.Msg.GetBackupTarget(), settings)
		if err != nil {
			return err
		}
		if response.Problems = plan.draft.problems; len(response.Problems) > 0 {
			return nil
		}
		if text := request.Msg.GetManifest(); text != "" {
			plan.manifest = text
		}
		if err := s.checkConversion(ctx, tx, &plan, withoutSecrets); err != nil {
			return err
		}
		response.Manifest, response.Revision, response.Notes, response.Warnings = plan.manifest, plan.revision, plan.draft.notes, plan.warnings
		response.NewSecrets, response.BackedUp = plan.newSecrets, plan.backedUp
		response.StartTimeout = durationpb.New(startTimeout)
		if len(plan.backedUp) > 0 {
			response.BackupTarget = plan.Backup.Target
			response.FreezeLimit = durationpb.New(time.Duration(plan.Backup.FreezeLimit))
			response.BackupSourceBytes = plan.backupSourceBytes()
		}
		for _, intent := range plan.New {
			if intent.Desired == model.DesiredRunning && intent.Health == nil {
				response.UncheckedWorkloads = append(response.UncheckedWorkloads, intent.Name)
			}
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func (s stackService) StartConversion(ctx context.Context, request *connect.Request[pb.StartConversionRequest]) (*connect.Response[pb.StartConversionResponse], error) {
	response, name := &pb.StartConversionResponse{}, request.Msg.GetStack()
	// A repeated request finds no existing container any more, and gets the first reply.
	settings, problem := s.readSettings(ctx, name)
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if problem != nil {
			return nil, problem
		}
		plan, err := s.newConversion(ctx, tx, name, "", settings)
		if err != nil {
			return nil, err
		}
		plan.manifest = request.Msg.GetManifest()
		save := func(stack manifest.Stack, names []string) (manifest.Stack, error) {
			return stack, s.saveNewSecrets(tx, plan.draft.secrets, names)
		}
		if err := s.checkConversion(ctx, tx, &plan, save); err != nil {
			return nil, err
		}
		if err := tx.TouchStack(name, request.Msg.GetRevision()); err != nil {
			return nil, err
		}
		if err := tx.AddEvent(store.Event{Kind: "stack.convert", Node: plan.node.Name, Stack: name, Message: "new containers take the place of the existing ones"}); err != nil {
			return nil, err
		}
		if len(plan.backedUp) == 0 {
			return []string{plan.node.ID}, stopOldContainers(tx, &plan.Conversion)
		}
		plan.Step = store.ConversionPrepare
		writers := slices.Clone(plan.Old)
		for index := range writers {
			writers[index].Volumes = plan.New[index].Volumes
		}
		return []string{plan.node.ID}, errors.Join(tx.SaveConversion(plan.Conversion), saveConverted(tx, plan.Conversion, writers, ""))
	})
	return connect.NewResponse(response), err
}

func (s stackService) UndoConversion(ctx context.Context, request *connect.Request[pb.UndoConversionRequest]) (*connect.Response[pb.UndoConversionResponse], error) {
	response := &pb.UndoConversionResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		stack, node, workloads, err := s.stack(ctx, tx, request.Msg.GetStack(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		conversion, err := tx.Conversion(stack.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if _, problem := s.oldContainers(conversion, stack, workloads); problem != "" {
			return nil, invalid("the old containers of %s cannot come back: %s", stack.Name, problem)
		}
		if err := s.checkHold(node); err != nil {
			return nil, err
		}
		if busy, err := isUpdating(tx, stack.Name); err != nil || busy {
			return nil, errors.Join(err, invalid("an app of the stack %s is being updated", stack.Name))
		}
		if err := tx.TouchStack(stack.Name, request.Msg.GetRevision()); err != nil {
			return nil, err
		}
		if err := tx.AddEvent(store.Event{Kind: "stack.return", Node: node.Name, Stack: stack.Name, Message: "the existing containers take their place back"}); err != nil {
			return nil, err
		}
		return []string{node.ID}, removeNewContainers(tx, &conversion, "")
	})
	return connect.NewResponse(response), err
}

// readSettings asks the agent about the existing containers of a stack. It needs no transaction, because the settings of a
// container never change.
func (s stackService) readSettings(ctx context.Context, name string) (map[string]model.ContainerSettings, error) {
	var node store.Node
	var ids []string
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		_, home, workloads, err := s.stack(ctx, tx, name, store.RoleAdmin)
		for _, workload := range workloads {
			if workload.Intent.TakesOver() {
				ids = append(ids, workload.Intent.WorkloadID)
			}
		}
		node = home
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case len(ids) == 0:
		return nil, invalid("the stack %s has no existing container. Take some over first: fk adopt", name)
	case !s.fleet.node(node.ID).online():
		return nil, invalid("the node %s is not online", node.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, settingsTimeout)
	defer cancel()
	settings, problems := make([]model.ContainerSettings, len(ids)), make([]error, len(ids))
	slots := make(chan struct{}, settingsStreams)
	var reads sync.WaitGroup
	for index, id := range ids {
		reads.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			settings[index], problems[index] = s.containerSettings(ctx, node, id)
		})
	}
	reads.Wait()
	found := map[string]model.ContainerSettings{}
	for _, one := range settings {
		found[one.ID] = one
	}
	return found, errors.Join(problems...)
}

func (c *Controller) containerSettings(ctx context.Context, node store.Node, workloadID string) (settings model.ContainerSettings, err error) {
	var content []byte
	err = c.readStream(ctx, node.ID, &pb.OpenStream{WorkloadId: workloadID, Settings: true}, func(part *pb.SendStreamRequest) error {
		if content = append(content, part.GetData()...); len(content) > maximumSettingsSize {
			return invalid("the settings of a container are larger than 1 MiB")
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return settings, connect.NewError(connect.CodeUnavailable, errors.New("the node "+node.Name+" did not describe its containers in time. Try again"))
	}
	if err != nil {
		return settings, err
	}
	// An older agent sends the log instead, and it must not be shown here.
	if json.Unmarshal(content, &settings) != nil || settings.ID == "" || !settings.WritableMountsChecked {
		return model.ContainerSettings{}, invalid("the agent of %s is too old for this. Run: fk upgrade", node.Name)
	}
	return settings, nil
}

// oldContainers returns the names of the replaced containers that still exist, and why they cannot take their place back.
func (c *Controller) oldContainers(conversion store.Conversion, stack store.Stack, workloads []store.Workload) (names []string, problem string) {
	if conversion.Step != store.ConversionSuccess {
		return nil, "the stack has no new containers in the place of old ones"
	}
	discovered := c.discoveries.of(stack.NodeID).workloads
	for _, intent := range conversion.New {
		old := slices.IndexFunc(discovered, func(found model.Discovered) bool { return found.RuntimeID == intent.Replaces })
		if old < 0 {
			problem = "the old container of " + intent.Name + " does not exist any more"
			continue
		}
		names = append(names, discovered[old].Name)
		present := slices.IndexFunc(workloads, func(workload store.Workload) bool { return workload.Intent.WorkloadID == intent.WorkloadID })
		if present < 0 || workloads[present].Intent.Container.Image != intent.Container.Image || workloads[present].Intent.Desired == model.DesiredRemoved {
			problem = intent.Name + " has another version now, and the old one could not read its data"
		}
	}
	if problem == "" && !reflect.DeepEqual(conversion.Volumes, stack.Volumes) {
		problem = "the stack has other volumes now"
	}
	return names, problem
}

func (c *Controller) conversionView(tx *store.Tx, stack store.Stack, workloads []store.Workload) (*pb.Conversion, error) {
	conversion, err := tx.Conversion(stack.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names, problem := c.oldContainers(conversion, stack, workloads)
	return &pb.Conversion{
		State: conversionStates[conversion.Step], Error: conversion.Error, ChangedAt: wire.FromTime(conversion.ChangedAt), OldContainers: names, CanUndo: problem == "",
	}, nil
}
