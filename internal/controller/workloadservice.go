package controller

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// maximumLease ends a lease that somebody forgot.
const maximumLease = 7 * 24 * time.Hour

type workloadService struct {
	pbconnect.UnimplementedWorkloadServiceHandler
	*Controller
}

// workload loads a workload that the caller may use with the role.
func (c *Controller) workload(ctx context.Context, tx *store.Tx, id string, role store.Role) (store.Workload, store.Node, error) {
	workload, err := tx.Workload(id)
	if err != nil {
		return workload, store.Node{}, err
	}
	if err := callerOf(ctx).require(role, workload.NodeID, workload.Intent.Stack); err != nil {
		return store.Workload{}, store.Node{}, err
	}
	node, err := tx.Node(workload.NodeID)
	return workload, node, err
}

func (s workloadService) Get(ctx context.Context, request *connect.Request[pb.WorkloadServiceGetRequest]) (*connect.Response[pb.WorkloadServiceGetResponse], error) {
	response := &pb.WorkloadServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		workload, node, err := s.workload(ctx, tx, request.Msg.GetId(), store.RoleViewer)
		if err != nil {
			return err
		}
		facts, err := s.readClusterFacts(tx)
		if err != nil {
			return err
		}
		response.Workload = s.workloadView(node, workload, facts)
		text, err := manifest.Export(manifest.Stack{
			Name: workload.Intent.Stack, Node: node.Name, Volumes: workload.Intent.Volumes, Workloads: []manifest.Workload{{Intent: workload.Intent}},
		})
		response.Configuration = string(text)
		return err
	})
	return connect.NewResponse(response), err
}

func (s workloadService) List(ctx context.Context, request *connect.Request[pb.WorkloadServiceListRequest]) (*connect.Response[pb.WorkloadServiceListResponse], error) {
	response := &pb.WorkloadServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		facts, err := s.readClusterFacts(tx)
		if err != nil {
			return err
		}
		byID := map[string]store.Node{}
		for _, node := range nodes {
			byID[node.ID] = node
		}
		workloads, err := tx.Workloads(request.Msg.GetStack())
		for _, workload := range workloads {
			if callerOf(ctx).can(store.RoleViewer, workload.NodeID, workload.Intent.Stack) {
				response.Workloads = append(response.Workloads, s.workloadView(byID[workload.NodeID], workload, facts))
			}
		}
		return err
	})
	return connect.NewResponse(response), err
}

// workloadChange is a request that gives each target a new generation.
type workloadChange struct {
	kind    string
	role    store.Role
	targets []*pb.Target
	// edit returns false when the workload needs no change.
	edit func(*model.Intent) (bool, error)
	// ofRemoval allows the change while a request, a move or a conversion removes the containers.
	ofRemoval bool
}

func (s workloadService) Start(ctx context.Context, request *connect.Request[pb.StartRequest]) (*connect.Response[pb.StartResponse], error) {
	response := &pb.StartResponse{}
	err := s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, workloadChange{
		kind: "start", role: store.RoleOperator, targets: request.Msg.GetTargets(),
		edit: func(intent *model.Intent) (bool, error) {
			changed := intent.Desired != model.DesiredRunning
			intent.Desired = model.DesiredRunning
			return changed, nil
		},
	})
	return connect.NewResponse(response), err
}

func (s workloadService) Stop(ctx context.Context, request *connect.Request[pb.StopRequest]) (*connect.Response[pb.StopResponse], error) {
	response := &pb.StopResponse{}
	force := request.Msg.GetForce()
	change := workloadChange{
		kind: "stop", role: store.RoleOperator, targets: request.Msg.GetTargets(),
		edit: func(intent *model.Intent) (bool, error) {
			changed := intent.Desired != model.DesiredStopped || force
			if intent.ForceStop = force; intent.Desired != model.DesiredRemoved {
				intent.Desired = model.DesiredStopped
			}
			return changed, nil
		},
		ofRemoval: force,
	}
	if force {
		change.kind, change.role = "forced stop", store.RoleAdmin
		if len(change.targets) != 1 {
			return nil, invalid("a forced stop needs exactly one workload")
		}
	}
	return connect.NewResponse(response), s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, change)
}

func (s workloadService) Restart(ctx context.Context, request *connect.Request[pb.RestartRequest]) (*connect.Response[pb.RestartResponse], error) {
	response := &pb.RestartResponse{}
	err := s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, workloadChange{
		kind: "restart", role: store.RoleOperator, targets: request.Msg.GetTargets(),
		edit: func(intent *model.Intent) (bool, error) {
			if intent.Desired != model.DesiredRunning {
				return false, invalid("%s/%s is stopped. Use start", intent.Stack, intent.Name)
			}
			if intent.Task != nil {
				return false, nil // its next run gets a new container anyway
			}
			intent.Restart++
			return true, nil
		},
	})
	return connect.NewResponse(response), err
}

func (s workloadService) Run(ctx context.Context, request *connect.Request[pb.RunRequest]) (*connect.Response[pb.RunResponse], error) {
	response := &pb.RunResponse{}
	err := s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, workloadChange{
		kind: "run", role: store.RoleOperator, targets: []*pb.Target{request.Msg.GetTarget()},
		edit: func(intent *model.Intent) (bool, error) {
			switch {
			case intent.Task == nil:
				return false, invalid("%s/%s is no task", intent.Stack, intent.Name)
			case intent.Desired != model.DesiredRunning:
				return false, invalid("%s/%s is stopped. Use start", intent.Stack, intent.Name)
			}
			intent.Restart++
			return true, nil
		},
	})
	return connect.NewResponse(response), err
}

func (s workloadService) Retry(ctx context.Context, request *connect.Request[pb.RetryRequest]) (*connect.Response[pb.RetryResponse], error) {
	response := &pb.RetryResponse{}
	err := s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, workloadChange{
		kind: "retry", role: store.RoleOperator, targets: request.Msg.GetTargets(),
		edit: func(*model.Intent) (bool, error) { return true, nil },
	})
	return connect.NewResponse(response), err
}

func (s workloadService) Resolve(ctx context.Context, request *connect.Request[pb.ResolveRequest]) (*connect.Response[pb.ResolveResponse], error) {
	response := &pb.ResolveResponse{}
	if request.Msg.GetOperationId() == "" {
		return nil, invalid("the operation ID is missing")
	}
	err := s.changeWorkloads(ctx, request.Msg, response, &response.JobIds, workloadChange{
		kind: "resolve", role: store.RoleAdmin, targets: []*pb.Target{request.Msg.GetTarget()},
		edit: func(intent *model.Intent) (bool, error) {
			intent.ResolveOperation = request.Msg.GetOperationId()
			return true, nil
		},
	})
	return connect.NewResponse(response), err
}

// KeepAwake asks the agent to save a lease and waits until a report confirms it. A repeat has the
// same ID and only starts the time again, so no request record is needed.
func (s workloadService) KeepAwake(ctx context.Context, request *connect.Request[pb.KeepAwakeRequest]) (*connect.Response[pb.KeepAwakeResponse], error) {
	duration := request.Msg.GetDuration().AsDuration()
	if request.Msg.GetChange().GetRequestId() == "" {
		return nil, invalid("the request ID is missing")
	}
	if duration < 0 || duration > maximumLease {
		return nil, invalid("a workload can stay awake for at most 7 days")
	}
	var node store.Node
	var intent model.Intent
	if err := s.store.Read(ctx, func(tx *store.Tx) error {
		workload, itsNode, err := s.workload(ctx, tx, request.Msg.GetWorkloadId(), store.RoleOperator)
		node, intent = itsNode, workload.Intent
		return err
	}); err != nil {
		return nil, err
	}
	if intent.FreezeAfter == 0 {
		return nil, invalid("%s/%s never sleeps, because its manifest has no idle", intent.Stack, intent.Name)
	}
	if err := s.awaken(ctx, node); err != nil {
		return nil, err
	}
	lease := &pb.KeepAwake{WorkloadId: intent.WorkloadID, LeaseId: request.Msg.GetChange().GetRequestId(), Duration: request.Msg.GetDuration()}
	response := &pb.KeepAwakeResponse{}
	err := s.fleet.request(ctx, node.ID, &pb.SessionResponse{Message: &pb.SessionResponse_KeepAwake{KeepAwake: lease}}, func() bool {
		last, _, _ := s.fleet.observed(node.ID, intent.WorkloadID)
		response.Until = wire.FromTime(last.status.AwakeUntil)
		return last.status.LeaseID == lease.LeaseId
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	message := "the workload may sleep again"
	if duration > 0 {
		message = "the workload stays awake for " + model.Duration(duration).String()
	}
	err = s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		return tx.AddEvent(store.Event{Kind: "workload.lease", Node: node.Name, Stack: intent.Stack, Workload: intent.Name, Message: message})
	})
	return connect.NewResponse(response), err
}

// changeWorkloads saves a change of several workloads. The jobs point into the reply.
func (s workloadService) changeWorkloads(ctx context.Context, request changeRequest, reply proto.Message, jobs *[]string, change workloadChange) error {
	if len(change.targets) == 0 || len(change.targets) > 64 {
		return invalid("the request needs 1 to 64 workloads")
	}
	return s.change(ctx, request, reply, func(tx *store.Tx) ([]string, error) {
		var nodeIDs []string
		stacks := map[string]bool{}
		for _, target := range change.targets {
			workload, node, err := s.workload(ctx, tx, target.GetWorkloadId(), change.role)
			if err != nil {
				return nil, err
			}
			job, err := s.changeWorkload(tx, node, workload.Intent, target.GetExpectedGeneration(), change)
			if err != nil {
				return nil, err
			}
			if job != "" {
				*jobs = append(*jobs, job)
				nodeIDs, stacks[workload.Intent.Stack] = append(nodeIDs, node.ID), true
			}
		}
		for name := range stacks {
			stack, err := tx.Stack(name)
			if err != nil {
				return nil, err
			}
			if err := tx.TouchStack(name, stack.Revision); err != nil {
				return nil, err
			}
		}
		return nodeIDs, nil
	})
}

// changeWorkload returns the new job, or "" when nothing changes.
func (c *Controller) changeWorkload(tx *store.Tx, node store.Node, intent model.Intent, expected uint64, change workloadChange) (string, error) {
	if err := c.checkHold(node); err != nil {
		return "", err
	}
	removed := intent.Desired == model.DesiredRemoved
	if !removed || !change.ofRemoval {
		if err := checkProcedures(tx, intent.Stack); err != nil {
			return "", err
		}
	}
	if intent.Generation != expected {
		return "", store.ErrVersion
	}
	if removed && !change.ofRemoval {
		return "", invalid("%s/%s is being removed", intent.Stack, intent.Name)
	}
	intent.ForceStop, intent.ResolveOperation = false, ""
	if changed, err := change.edit(&intent); err != nil || !changed {
		return "", err
	}
	intent.NextGeneration()
	job, err := tx.SaveIntent(intent, change.kind)
	if err != nil {
		return "", err
	}
	event := store.Event{Kind: "workload.changed", Node: node.Name, Stack: intent.Stack, Workload: intent.Name, Message: change.kind + " requested"}
	if intent.ForceStop {
		event.Severity = store.SeverityWarning
	}
	return job, tx.AddEvent(event)
}
