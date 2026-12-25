package controller

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/wire"
)

type jobService struct{ *Controller }

func jobMessage(job store.Job) *pb.Job {
	return &pb.Job{
		Id: job.ID, Sequence: job.Sequence, WorkloadId: job.WorkloadID, Stack: job.Stack, Workload: job.Workload, Generation: job.Generation,
		Kind: job.Kind, State: wire.Enum[pb.JobState](pb.JobState_value, "JOB_STATE_", job.State), Reason: job.Reason, Detail: job.Detail,
		Actor: job.Actor, CreatedAt: wire.FromTime(job.CreatedAt), FinishedAt: wire.FromTime(job.FinishedAt),
	}
}

func (s jobService) Get(ctx context.Context, request *connect.Request[pb.JobServiceGetRequest]) (*connect.Response[pb.JobServiceGetResponse], error) {
	if request.Msg.GetId() == "" {
		return nil, store.ErrNotFound
	}
	response := &pb.JobServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		jobs, err := tx.Jobs(store.JobFilter{ID: request.Msg.GetId()})
		if err != nil {
			return err
		}
		if len(jobs) == 0 {
			return store.ErrNotFound
		}
		// The workload may be gone, so the stack of the job decides. Its node covers the job while the stack exists.
		stack, err := tx.Stack(jobs[0].Stack)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		response.Job = jobMessage(jobs[0])
		return callerOf(ctx).require(store.RoleViewer, stack.NodeID, jobs[0].Stack)
	})
	return connect.NewResponse(response), err
}

func (s jobService) List(ctx context.Context, request *connect.Request[pb.JobServiceListRequest]) (*connect.Response[pb.JobServiceListResponse], error) {
	response := &pb.JobServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		jobs, err := tx.Jobs(store.JobFilter{
			WorkloadID: request.Msg.GetWorkloadId(), Unfinished: request.Msg.GetUnfinishedOnly(),
			Before: request.Msg.GetPage().GetBefore(), Limit: int(request.Msg.GetPage().GetLimit()),
		})
		for _, job := range jobs {
			response.Jobs = append(response.Jobs, jobMessage(job))
		}
		return err
	})
	return connect.NewResponse(response), err
}

// GetRequest finds the reply of a request of the same device.
func (s jobService) GetRequest(ctx context.Context, request *connect.Request[pb.GetRequestRequest]) (*connect.Response[pb.GetRequestResponse], error) {
	response := &pb.GetRequestResponse{}
	err := s.store.Write(ctx, callerOf(ctx).ID, func(tx *store.Tx) error {
		var content json.RawMessage
		err := tx.SavedReply(request.Msg.GetRequestId(), &content)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var reply struct{ JobIDs []string }
		response.Found = true
		err = json.Unmarshal(content, &reply)
		response.JobIds = reply.JobIDs
		return err
	})
	return connect.NewResponse(response), err
}

type eventService struct{ *Controller }

func eventMessage(event store.Event) *pb.Event {
	return &pb.Event{
		Id: event.ID, Time: wire.FromTime(event.Time), Kind: event.Kind, Message: event.Message, Actor: event.Actor,
		Node: event.Node, Stack: event.Stack, Workload: event.Workload, Severity: string(event.Severity),
	}
}

func (s eventService) List(ctx context.Context, request *connect.Request[pb.EventServiceListRequest]) (*connect.Response[pb.EventServiceListResponse], error) {
	response := &pb.EventServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		events, err := tx.Events(store.EventFilter{
			Node: request.Msg.GetNode(), Stack: request.Msg.GetStack(), Workload: request.Msg.GetWorkload(),
			Before: request.Msg.GetPage().GetBefore(), Limit: int(request.Msg.GetPage().GetLimit()),
		})
		for _, event := range events {
			response.Events = append(response.Events, eventMessage(event))
		}
		return err
	})
	return connect.NewResponse(response), err
}

// Watch sends new events, and an empty message when only a state changed.
func (s eventService) Watch(ctx context.Context, request *connect.Request[pb.WatchRequest], stream *connect.ServerStream[pb.WatchResponse]) error {
	last := request.Msg.GetAfter()
	if last == 0 {
		if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
			last, err = tx.LastEvent()
			return err
		}); err != nil {
			return err
		}
	}
	for {
		changed := s.fleet.changed()
		var events []store.Event
		if last > 0 {
			if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
				events, err = tx.Events(store.EventFilter{After: last})
				return err
			}); err != nil {
				return err
			}
		}
		for _, event := range events {
			last = event.ID
			if err := stream.Send(&pb.WatchResponse{Event: eventMessage(event)}); err != nil {
				return err
			}
		}
		if len(events) == 0 {
			if err := stream.Send(&pb.WatchResponse{}); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
		// A busy cluster must not flood the watcher.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
