package controller

import (
	"context"
	"slices"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// newestDeploys is the length of the list for all workloads together.
const newestDeploys = 20

func (s deployService) List(ctx context.Context, request *connect.Request[pb.DeployServiceListRequest]) (*connect.Response[pb.DeployServiceListResponse], error) {
	response := &pb.DeployServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		if request.Msg.GetWorkloadId() == "" {
			response.Deploys, err = s.newestDeploys(ctx, tx)
			return err
		}
		workload, node, err := s.workload(ctx, tx, request.Msg.GetWorkloadId(), store.RoleViewer)
		if err != nil || workload.Intent.Container == nil || workload.Intent.Container.Build == nil {
			return err
		}
		if response.SwitchWarning, err = s.switchWarning(ctx, tx, node, workload.Intent); err != nil {
			return err
		}
		if response.Commit, err = s.commitView(tx, workload.Intent); err != nil {
			return err
		}
		if problem, found := s.commits.pullProblems.Load(workload.Intent.WorkloadID); found {
			response.PullRequestsProblem = problem.(string)
		}
		tests, err := tx.PullTests(workload.Intent.WorkloadID)
		if err != nil {
			return err
		}
		for _, test := range tests {
			if test.Configuration != pullTestSource(workload.Intent) {
				continue
			}
			view := s.deployViews(workload, []store.Deploy{test.Deploy})[0]
			view.State = s.pullTestState(test)
			response.PullTests = append(response.PullTests, view)
		}
		deploys, err := tx.Deploys(workload.Intent.WorkloadID)
		response.Deploys = s.deployViews(workload, deploys)
		return err
	})
	return connect.NewResponse(response), err
}

func (s deployService) newestDeploys(ctx context.Context, tx *store.Tx) (views []*pb.Deploy, err error) {
	workloads, err := tx.Workloads("")
	if err != nil {
		return nil, err
	}
	deploys, err := tx.Deploys("")
	if err != nil {
		return nil, err
	}
	byWorkload := map[string][]store.Deploy{}
	for _, deploy := range deploys {
		byWorkload[deploy.WorkloadID] = append(byWorkload[deploy.WorkloadID], deploy)
	}
	for _, workload := range workloads {
		if callerOf(ctx).can(store.RoleViewer, workload.NodeID, workload.Intent.Stack) {
			views = append(views, s.deployViews(workload, byWorkload[workload.Intent.WorkloadID])...)
		}
	}
	slices.SortStableFunc(views, func(a, b *pb.Deploy) int { return b.GetAt().AsTime().Compare(a.GetAt().AsTime()) })
	return views[:min(len(views), newestDeploys)], nil
}

// deployViews shows all deploys of one workload, the newest first.
func (s deployService) deployViews(workload store.Workload, deploys []store.Deploy) []*pb.Deploy {
	images := store.RollbackImages(deploys)
	var views []*pb.Deploy
	for _, deploy := range deploys {
		view := &pb.Deploy{
			Id: deploy.ID, WorkloadId: deploy.WorkloadID, Stack: workload.Intent.Stack, Workload: workload.Intent.Name, Image: deploy.Image,
			At: wire.FromTime(deploy.At), EndedAt: wire.FromTime(deploy.EndedAt), Actor: deploy.Actor, Node: deploy.Node, Problem: deploy.Problem, State: s.deployState(deploy), BeforeDeploy: deploy.BeforeDeploy,
		}
		if deploy.BeforeDeploy == "unknown" {
			if view.State == pb.DeployState_DEPLOY_STATE_RUNNING {
				view.BeforeDeploy = "running"
			} else if view.Problem == "" {
				view.Problem = unknownCommand
			}
		}
		if source := deploy.Source; source != nil {
			view.Commit = &pb.DeployedCommit{Repository: source.Repository, PullRequest: int32(source.PullRequest), Id: source.ID, Title: source.Title, Author: source.Author}
		}
		// Two deploys can have the same image. Only the newest one stands for it.
		if index := slices.Index(images, deploy.Image); index >= 0 {
			images = slices.Delete(images, index, index+1)
			view.Current = workload.Intent.Container != nil && workload.Intent.Container.Image == deploy.Image
			view.CanRollBack = !view.Current && workload.Intent.Container != nil && workload.Intent.Container.Build != nil
		}
		views = append(views, view)
	}
	return views
}

func (s deployService) deployState(deploy store.Deploy) pb.DeployState {
	switch {
	case deploy.Image != "":
		return pb.DeployState_DEPLOY_STATE_SUCCEEDED
	case deploy.Stopped:
		return pb.DeployState_DEPLOY_STATE_STOPPED
	case deploy.Problem != "":
		return pb.DeployState_DEPLOY_STATE_FAILED
	case s.fleet.build(deploy.ID) != nil:
		return pb.DeployState_DEPLOY_STATE_RUNNING
	}
	return pb.DeployState_DEPLOY_STATE_INTERRUPTED
}

func (s deployService) pullTestState(test store.PullTest) pb.DeployState {
	if !test.RetryAt.IsZero() {
		return pb.DeployState_DEPLOY_STATE_INTERRUPTED
	}
	if !test.EndedAt.IsZero() && test.Problem == "" {
		return pb.DeployState_DEPLOY_STATE_SUCCEEDED
	}
	return s.deployState(test.Deploy)
}

// findDeploy loads a deploy of a workload that the caller may operate.
func (s deployService) findDeploy(ctx context.Context, tx *store.Tx, id string) (store.Deploy, store.Workload, store.Node, error) {
	deploy, err := tx.Deploy(id)
	if err != nil {
		return deploy, store.Workload{}, store.Node{}, err
	}
	workload, node, err := s.workload(ctx, tx, deploy.WorkloadID, store.RoleOperator)
	return deploy, workload, node, err
}

// StopDeploy may run twice without harm, so it needs no request record.
func (s deployService) StopDeploy(ctx context.Context, request *connect.Request[pb.StopDeployRequest]) (*connect.Response[pb.StopDeployResponse], error) {
	response := connect.NewResponse(&pb.StopDeployResponse{})
	name := callerOf(ctx).Name
	stopped := stoppedBuild(name + " stopped this build")
	err := s.store.Write(ctx, name, func(tx *store.Tx) error {
		deploy, workload, node, err := s.findDeploy(ctx, tx, request.Msg.GetDeployId())
		open := s.fleet.build(request.Msg.GetDeployId())
		if err != nil || open == nil || !deploy.EndedAt.IsZero() {
			return err
		}
		if deploy.BeforeDeploy != "" {
			return invalid("the pre-deploy command may already be running. Check its result before another deploy")
		}
		deploy.Stopped, deploy.Problem = true, stopped.Error()
		if open.testsOnly {
			test := store.PullTest{Deploy: deploy, Configuration: open.configuration}
			if err := tx.EndPullTest(test, open.log.end()); err != nil {
				return err
			}
			return tx.AddEvent(store.Event{Kind: "tests.stopped", Node: node.Name, Stack: workload.Intent.Stack, Workload: workload.Intent.Name, Message: "stopped the pull request tests"})
		}
		if err := tx.EndDeploy(deploy, open.log.end()); err != nil {
			return err
		}
		if deploy.Source != nil {
			commit := store.Commit{WorkloadID: deploy.WorkloadID, ID: deploy.Source.ID, Source: open.configuration, TriedAt: deploy.At, Stopped: true, Problem: deploy.Problem}
			if err := tx.SaveCommit(commit); err != nil {
				return err
			}
		}
		return tx.AddEvent(store.Event{Kind: "deploy.stopped", Node: node.Name, Stack: workload.Intent.Stack, Workload: workload.Intent.Name, Message: "stopped the build"})
	})
	if err != nil {
		return nil, err
	}
	if open := s.fleet.build(request.Msg.GetDeployId()); open != nil {
		open.fail(connect.NewError(connect.CodeAborted, stopped))
	}
	return response, nil
}

func (s deployService) StreamDeployLog(ctx context.Context, request *connect.Request[pb.StreamDeployLogRequest], stream *connect.ServerStream[pb.StreamDeployLogResponse]) error {
	// A build saves its log before it ends, so this order finds the log in one of the two places.
	open := s.fleet.build(request.Msg.GetDeployId())
	var saved []byte
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		if _, _, _, err := s.findDeploy(ctx, tx, request.Msg.GetDeployId()); err != nil {
			return err
		}
		var err error
		saved, err = tx.DeployLog(request.Msg.GetDeployId())
		return err
	})
	send := func(part []byte) error { return stream.Send(&pb.StreamDeployLogResponse{Log: part}) }
	switch {
	case err != nil:
		return err
	case open != nil:
		return open.followLog(ctx, send)
	case len(saved) == 0:
		return nil
	}
	return send(saved)
}
