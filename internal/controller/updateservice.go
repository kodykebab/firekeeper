package controller

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/catalog"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

var updateStates = map[store.UpdateStep]pb.UpdateState{
	store.UpdateScheduled: pb.UpdateState_UPDATE_STATE_SCHEDULED,
	store.UpdateCanceled:  pb.UpdateState_UPDATE_STATE_CANCELED,
	store.UpdateBackup:    pb.UpdateState_UPDATE_STATE_BACKING_UP,
	store.UpdateStart:     pb.UpdateState_UPDATE_STATE_STARTING,
	store.UpdateReturn:    pb.UpdateState_UPDATE_STATE_RETURNING,
	store.UpdateSuccess:   pb.UpdateState_UPDATE_STATE_SUCCEEDED,
	store.UpdateFailure:   pb.UpdateState_UPDATE_STATE_FAILED,
}

func (s catalogService) ListUpdates(ctx context.Context, _ *connect.Request[pb.ListUpdatesRequest]) (*connect.Response[pb.ListUpdatesResponse], error) {
	response := &pb.ListUpdatesResponse{}
	apps, err := s.apps()
	if err != nil {
		return nil, err
	}
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Updates()
		if err != nil {
			return err
		}
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		previews, err := tx.Previews()
		if err != nil {
			return err
		}
		for _, name := range names {
			if slices.ContainsFunc(previews, func(p store.Preview) bool { return p.Stack == name }) {
				continue
			}
			stack, err := tx.Stack(name)
			if err != nil {
				return err
			}
			if !callerOf(ctx).can(store.RoleViewer, stack.NodeID, stack.Name) {
				continue
			}
			updates, err := updatesOf(tx, apps, stack, saved)
			if err != nil {
				return err
			}
			for _, update := range updates {
				update.ReadOnly = !callerOf(ctx).can(store.RoleAdmin, stack.NodeID, stack.Name)
			}
			response.Updates = append(response.Updates, updates...)
			images, err := registryImages(tx, stack)
			if err != nil {
				return err
			}
			for _, image := range images {
				image.CanCheck = callerOf(ctx).can(store.RoleAdmin, stack.NodeID, stack.Name)
			}
			response.Images = append(response.Images, images...)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

// updatesOf returns the last update of the stack and the apps that have a newer version now.
func updatesOf(tx *store.Tx, apps []catalog.App, stack store.Stack, saved []store.Update) ([]*pb.AppUpdate, error) {
	available, err := availableUpdates(tx, apps, stack)
	if err != nil {
		return nil, err
	}
	var result []*pb.AppUpdate
	index := slices.IndexFunc(saved, func(update store.Update) bool { return update.Stack == stack.Name })
	if index >= 0 {
		last := saved[index]
		result = append(result, &pb.AppUpdate{
			Stack: stack.Name, App: last.App, Title: last.App, From: last.From, To: last.To, State: updateStates[last.Step], Error: last.Error, ChangedAt: wire.FromTime(last.ChangedAt),
		})
		if last.Step == store.UpdateScheduled {
			result[0].ScheduleId = last.Window.ID
			result[0].Starts = wire.FromTime(last.Window.Starts)
			result[0].Ends = wire.FromTime(last.Window.Ends)
			result[0].Images = map[string]string{}
			for name, w := range last.Workloads {
				result[0].Images[name] = w.New
			}
		}
		if !last.Finished() {
			return result, nil
		}
		if last.Step == store.UpdateCanceled {
			result = nil
		}
	}
	for _, update := range available {
		message := &pb.AppUpdate{Stack: stack.Name, App: update.App.ID(), State: pb.UpdateState_UPDATE_STATE_AVAILABLE}
		if len(result) > 0 && result[0].GetApp() == message.GetApp() && result[0].GetTo() == update.App.Version {
			message = result[0] // the last try failed or still runs
		} else {
			result = append(result, message)
		}
		message.Images = update.Images
		message.Revision = stack.Revision
		message.Stateless = len(stack.Volumes) == 0
		if stack.Backup != nil {
			message.BackupTarget = stack.Backup.Target
		}
		message.Title, message.Homepage, message.From, message.To = update.App.Title, update.App.Homepage, update.From, update.App.Version
		message.Major, message.WithoutBackup, message.NewRights = update.Major, stack.Backup == nil && len(stack.Volumes) > 0, update.Rights
	}
	return result, nil
}

func availableUpdates(tx *store.Tx, apps []catalog.App, stack store.Stack) ([]catalog.Update, error) {
	workloads, err := tx.Workloads(stack.Name)
	if err != nil {
		return nil, err
	}
	var intents []model.Intent
	for _, workload := range workloads {
		if workload.Intent.Desired != model.DesiredRemoved {
			intents = append(intents, workload.Intent)
		}
	}
	updates := catalog.Updates(apps, intents)
	node, err := tx.Node(stack.NodeID)
	if err != nil {
		return nil, err
	}
	for _, i := range intents {
		if !registryWorkload(i) || slices.ContainsFunc(updates, func(u catalog.Update) bool { return u.Images[i.Name] != "" }) {
			continue
		}
		check, err := tx.ImageCheck(i.WorkloadID, i.Container.Image, node.Information.Architecture)
		if err != nil {
			return nil, err
		}
		if check.Candidate == "" || check.Problem != "" {
			continue
		}
		if update, ok := catalog.RegistryUpdate(i, check.Candidate, check.Releases); ok {
			updates = append(updates, update)
		}
	}
	return updates, nil
}

func (s catalogService) StartUpdate(ctx context.Context, request *connect.Request[pb.StartUpdateRequest]) (*connect.Response[pb.StartUpdateResponse], error) {
	response, wanted := &pb.StartUpdateResponse{}, request.Msg
	apps, err := s.apps()
	if err != nil {
		return nil, err
	}
	err = s.change(ctx, wanted, response, func(tx *store.Tx) ([]string, error) {
		stack, node, _, err := s.stack(ctx, tx, wanted.GetStack(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		if s.fleet.node(node.ID).inMaintenance() {
			return nil, invalid("the node is in maintenance")
		}
		if err := s.checkHold(node); err != nil {
			return nil, err
		}
		update, err := newUpdate(tx, apps, stack, node, wanted)
		if err != nil {
			return nil, err
		}
		if wanted.Starts != nil || wanted.Ends != nil {
			if !wanted.Starts.IsValid() || !wanted.Ends.IsValid() || !wanted.Starts.AsTime().Before(wanted.Ends.AsTime()) || !time.Now().Before(wanted.Ends.AsTime()) {
				return nil, invalid("choose a start and a later end in the future")
			}
			if len(wanted.Images) == 0 || wanted.Revision == 0 {
				return nil, invalid("review the pinned images before scheduling")
			}
			if len(stack.Volumes) > 0 && stack.Backup == nil {
				return nil, invalid("configure a backup target before scheduling a stateful update")
			}
			update.Window = &store.UpdateWindow{ID: uuid.NewString(), DeviceID: callerOf(ctx).ID, NodeID: node.ID, Architecture: node.Information.Architecture, Revision: stack.Revision, Starts: wanted.Starts.AsTime(), Ends: wanted.Ends.AsTime()}
			update.Step = store.UpdateScheduled
			if err := tx.SaveUpdate(update); err != nil {
				return nil, err
			}
			return nil, tx.AddEvent(store.Event{Kind: "app.scheduled", Node: node.Name, Stack: stack.Name, Message: update.App + " approved for " + update.Window.Starts.Format(time.RFC3339) + " to " + update.Window.Ends.Format(time.RFC3339)})
		}
		return []string{node.ID}, s.beginUpdate(tx, &update, stack, node)
	})
	if err == nil {
		s.fleet.allIntentsChanged()
	}
	return connect.NewResponse(response), err
}

func (s catalogService) CancelUpdate(ctx context.Context, request *connect.Request[pb.CancelUpdateRequest]) (*connect.Response[pb.CancelUpdateResponse], error) {
	response := &pb.CancelUpdateResponse{}
	r := request.Msg
	err := s.change(ctx, r, response, func(tx *store.Tx) ([]string, error) {
		stack, node, _, err := s.stack(ctx, tx, r.Stack, store.RoleViewer)
		if err != nil {
			return nil, err
		}
		if err := callerOf(ctx).require(store.RoleAdmin, node.ID, stack.Name); err != nil {
			return nil, err
		}
		u, err := tx.Update(r.Stack)
		if err != nil {
			return nil, err
		}
		if u.Step != store.UpdateScheduled || u.Window.ID != r.ScheduleId {
			return nil, invalid("the schedule changed or the update started. Refresh its status")
		}
		u.Step = store.UpdateCanceled
		if err := tx.SaveUpdate(u); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "app.canceled", Node: node.Name, Stack: stack.Name, Message: "canceled the scheduled update of " + u.App})
	})
	return connect.NewResponse(response), err
}

func newUpdate(tx *store.Tx, apps []catalog.App, stack store.Stack, node store.Node, wanted *pb.StartUpdateRequest) (update store.Update, err error) {
	previews, err := tx.Previews()
	if err != nil {
		return update, err
	}
	if slices.ContainsFunc(previews, func(p store.Preview) bool { return p.Stack == stack.Name }) {
		return update, invalid("previews follow their repository")
	}
	saved, err := tx.Updates()
	if err != nil {
		return update, err
	}
	if slices.ContainsFunc(saved, func(other store.Update) bool { return other.Stack == stack.Name && !other.Finished() }) {
		return update, connect.NewError(connect.CodeFailedPrecondition, errors.New("an app of the stack "+stack.Name+" is being updated already"))
	}
	available, err := availableUpdates(tx, apps, stack)
	if err != nil {
		return update, err
	}
	index := slices.IndexFunc(available, func(update catalog.Update) bool { return update.App.ID() == wanted.GetApp() })
	if index < 0 {
		return update, invalid("the stack %s has no update for %s", stack.Name, wanted.GetApp())
	}
	found := available[index]
	if found.Major && (wanted.Starts != nil || wanted.Ends != nil) {
		return update, invalid("a major version needs immediate review and cannot be scheduled")
	}
	if found.Major && !wanted.AcceptMajor {
		return update, invalid("review and accept the major version change first")
	}
	if wanted.Revision != 0 && wanted.Revision != stack.Revision {
		return update, invalid("the stack changed. Review the update again")
	}
	if len(wanted.Images) > 0 && !maps.Equal(wanted.Images, found.Images) || strings.HasPrefix(found.App.Name, "@") && (len(wanted.Images) == 0 || wanted.Revision == 0) {
		return update, invalid("the image changed. Review the exact digest first")
	}
	if found.App.Version != wanted.GetTo() {
		return update, invalid("the newest version of %s is %s and not %s", found.App.Title, found.App.Version, wanted.GetTo())
	}
	if stack.Backup == nil && len(stack.Volumes) > 0 && !wanted.GetWithoutBackup() {
		return update, invalid("the stack %s has no backups, so its data cannot come back after a failed update. Turn on backups, or accept this risk", stack.Name)
	}
	if index := slices.IndexFunc(found.Rights, func(right string) bool { return !slices.Contains(wanted.GetAgreedRights(), right) }); index >= 0 {
		return update, invalid("the new version of %s asks for more access: %s. Agree to it first", found.App.Title, found.Rights[index])
	}
	intents, err := intentsOf(tx, stack.Name)
	if err != nil {
		return update, err
	}
	update = store.Update{Stack: stack.Name, App: found.App.ID(), From: found.From, To: found.App.Version, Workloads: map[string]store.UpdatedWorkload{}}
	for name, image := range found.Images {
		updated := store.UpdatedWorkload{Old: intents[name].Container.Image, New: image}
		if access, more := found.Access[name]; more {
			updated.Access = &store.UpdatedAccess{Old: intents[name].Container.Access(), New: access}
		}
		update.Workloads[name] = updated
	}
	return update, checkNewVersion(tx, update, node)
}
