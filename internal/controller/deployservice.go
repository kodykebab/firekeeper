package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	maximumArchive = 512 << 20
	// deployMargin lets the agent report the end of its own time limit.
	deployMargin = 5 * time.Minute
)

type deployService struct{ *Controller }

type deployStream = connect.BidiStream[pb.DeployRequest, pb.DeployResponse]

// Deploy passes the source to a node and the log to the caller. Nothing changes before the image is saved.
func (s deployService) Deploy(ctx context.Context, stream *deployStream) error {
	first, err := stream.Receive()
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil {
		return invalid("the first message must start the deploy")
	}
	result, err := s.deploy(ctx, start, nil, func(_ context.Context, open *build, accepted *pb.DeployAccepted) error {
		if err := stream.Send(&pb.DeployResponse{Accepted: accepted}); err != nil {
			return err
		}
		go open.receiveArchive(stream)
		return nil
	}, func(log []byte) error { return stream.Send(&pb.DeployResponse{Log: log}) })
	if err != nil {
		return err
	}
	return stream.Send(&pb.DeployResponse{Result: result})
}

// newCommit is a commit to deploy.
type newCommit struct {
	record store.Commit
	source store.DeployedCommit
}

// deploy builds an image on a node and gives it to the workload. Commit is nil for a source that a person sends. Feed starts
// to send the source. Its context ends with the build. Each build that starts is in the history, whatever its end.
func (s deployService) deploy(ctx context.Context, start *pb.DeployStart, commit *newCommit, feed func(context.Context, *build, *pb.DeployAccepted) error, log func([]byte) error) (*pb.DeployResult, error) {
	intent, node, warnings, err := s.prepareDeploy(ctx, start, false)
	if err != nil {
		return nil, err
	}
	if commit != nil && sourceOf(intent) != commit.record.Source {
		return nil, errNewSource
	}
	tests, err := s.buildTests(ctx, intent)
	if err != nil {
		return nil, err
	}
	limits := node.BuildLimits.OrDefault(node.Information.MemoryBytes)
	building, cancel := context.WithTimeout(ctx, limits.Time+deployMargin)
	defer cancel()
	if err := s.awaken(building, node); err != nil {
		return nil, err
	}
	open, err := s.fleet.openBuild(building, node, intent, tests, false)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	defer s.fleet.ring()
	defer s.fleet.closeBuild(open)
	deploy := store.Deploy{ID: open.id, WorkloadID: intent.WorkloadID, Node: node.Name}
	if commit != nil {
		deploy.Source = &commit.source
	}
	if err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error { return tx.StartDeploy(deploy) }); err != nil {
		return nil, err
	}
	s.fleet.ring()
	err = feed(building, open, &pb.DeployAccepted{
		Node: node.Name, Dockerfile: intent.Container.Build.Dockerfile, MaximumArchiveBytes: maximumArchive, Warnings: warnings,
	})
	if err == nil {
		deploy.Image, err = s.followBuild(building, open, log)
	}
	if err == nil && commit != nil && intent.Container.Build.WaitFor != nil {
		err = s.verifyCommit(building, intent, commit.record.ID)
	}
	if err == nil && intent.Container.Build.BeforeDeploy != nil && deploy.Image != intent.Container.Image {
		step := []byte("Running the pre-deploy command on the app node.\n")
		open.log.add(step)
		if err = log(step); err == nil {
			err = s.runBeforeDeploy(ctx, start, intent, &deploy, open, commit)
			if failure, ok := errors.AsType[failedBuild](err); ok {
				err = connect.NewError(connect.CodeFailedPrecondition, failure)
			}
		}
		if err == nil && commit != nil && intent.Container.Build.WaitFor != nil {
			err = s.verifyCommit(ctx, intent, commit.record.ID)
		}
	}
	if err == nil {
		var result *pb.DeployResult
		if result, err = s.saveDeploy(ctx, start, intent, deploy, commit, open.log.end()); err == nil {
			return result, nil
		}
	}
	if deploy.BeforeDeploy != "" {
		// An interrupted build can retry. A command may have changed external data.
		if deploy.BeforeDeploy == "succeeded" {
			err = fmt.Errorf("the pre-deploy command succeeded but the switch failed. Check for database changes: %s", textOf(err))
		}
		err = connect.NewError(connect.CodeFailedPrecondition, failedBuild(textOf(err)))
	}
	if ctx.Err() != nil || errors.Is(err, errCallerGone) {
		return nil, err // the history shows a build without an end as interrupted
	}
	if failed := s.saveFailedDeploy(ctx, deploy, open.log.end(), err); failed != nil && ctx.Err() == nil {
		if _, ok := errors.AsType[stoppedBuild](failed); ok {
			return nil, failed
		}
		s.log.Error("cannot save the end of a build", "stack", intent.Stack, "workload", intent.Name, "error", failed)
	}
	return nil, err
}

func (s deployService) saveFailedDeploy(ctx context.Context, deploy store.Deploy, log []byte, problem error) error {
	deploy.Image, deploy.Problem = "", textOf(problem)
	return s.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if err := checkStopped(tx, deploy.ID); err != nil {
			return err
		}
		return tx.EndDeploy(deploy, log)
	})
}

// A stop can arrive after the agent returns the image, while GitHub answers the final check.
func checkStopped(tx *store.Tx, id string) error {
	saved, err := tx.Deploy(id)
	if err != nil {
		return err
	}
	if saved.Stopped {
		return connect.NewError(connect.CodeAborted, stoppedBuild(saved.Problem))
	}
	return nil
}

// followBuild requires an image for a deploy and an explicit pass for a test run.
func (s deployService) followBuild(ctx context.Context, open *build, log func([]byte) error) (string, error) {
	disconnected := s.fleet.disconnected(open.nodeID)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-disconnected:
			return "", connect.NewError(connect.CodeUnavailable, errors.New("the build node went offline. The workload did not change"))
		case err := <-open.failed:
			return "", err
		case part, more := <-open.output:
			switch {
			case !more:
				return "", connect.NewError(connect.CodeUnavailable, errors.New("the build ended early. The workload did not change"))
			case part.GetError() != "":
				return "", connect.NewError(connect.CodeFailedPrecondition, failedBuild(part.GetError()))
			case open.testsOnly && part.GetImage() != "":
				return "", invalid("the agent built an image instead of running only the tests")
			case open.testsOnly && part.GetTested():
				return "", nil
			case part.GetImage() != "" && open.hasTests && !part.GetTested():
				return "", invalid("the agent of the node that builds is too old to run the tests. Run: fk upgrade")
			case part.GetImage() != "":
				return part.GetImage(), nil
			}
			open.log.add(part.GetLog())
			if err := log(part.GetLog()); err != nil {
				return "", err
			}
		}
	}
}

// prepareDeploy checks the request and selects the node that builds.
func (s deployService) prepareDeploy(ctx context.Context, start *pb.DeployStart, testsOnly bool) (intent model.Intent, builder store.Node, warnings []string, err error) {
	var candidates []store.Node
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		workload, node, err := s.deployable(ctx, tx, start.GetWorkloadId(), store.RoleAdmin)
		if err != nil {
			return err
		}
		intent = workload.Intent
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		if !testsOnly && imageKeeper(nodes) == nil {
			return invalid("no node keeps images. Set `images` in the agent.yaml of one node and restart its agent")
		}
		if !testsOnly && intent.Container.Build.BeforeDeploy != nil && !node.Information.SupportsBeforeDeploy {
			return invalid("the agent of %s cannot run a pre-deploy command. Run fk upgrade", node.Name)
		}
		if node.Information.Architecture == "" {
			return invalid("the agent of %s is too old to deploy apps, or it never connected", node.Name)
		}
		for _, candidate := range nodes {
			// The build runs code of the caller on this node.
			allowed := candidate.ID == node.ID || callerOf(ctx).can(store.RoleAdmin, candidate.ID, "")
			if allowed && (!testsOnly || candidate.Information.SupportsOpenTests) && candidate.Approved && candidate.Information.Architecture == node.Information.Architecture &&
				(start.GetBuildNode() == "" || start.GetBuildNode() == candidate.Name) && s.fleet.node(candidate.ID).online() {
				candidates = append(candidates, candidate)
			}
		}
		if testsOnly {
			if len(candidates) == 0 {
				return invalid("no online node for %s supports pull request tests. Check the agents and run fk upgrade", node.Information.Architecture)
			}
			return nil
		}
		if len(candidates) == 0 {
			return invalid("no node that is online can build for %s. It needs the processor %s", node.Name, node.Information.Architecture)
		}
		warning, err := s.switchWarning(ctx, tx, node, intent)
		if warning != "" {
			warnings = append(warnings, warning)
		}
		return err
	})
	if err != nil {
		return intent, builder, nil, err
	}
	builder, err = s.mostFreeMemory(ctx, candidates)
	return intent, builder, warnings, err
}

// deployable loads a workload that gets its image from a build.
func (s deployService) deployable(ctx context.Context, tx *store.Tx, id string, role store.Role) (store.Workload, store.Node, error) {
	workload, node, err := s.workload(ctx, tx, id, role)
	if err != nil {
		return workload, node, err
	}
	if workload.Intent.Container == nil || workload.Intent.Container.Build == nil {
		return workload, node, invalid("%s/%s has no `build` in its manifest", workload.Intent.Stack, workload.Intent.Name)
	}
	return workload, node, nil
}

// mostFreeMemory prefers a node that builds nothing else. A node without a recent sample comes last.
func (s deployService) mostFreeMemory(ctx context.Context, nodes []store.Node) (best store.Node, err error) {
	most := -1.0
	now := time.Now()
	for _, node := range nodes {
		free := 0.0
		series, err := s.metrics.Query(ctx, metricstore.Request{
			NodeID: node.ID, Targets: []string{metrics.Node}, Names: []string{"memory.available"},
			From: now.Add(-time.Minute), To: now, Step: metricstore.TenSeconds,
		}, now)
		if err != nil {
			return best, err
		}
		for _, one := range series {
			for _, point := range one.Points {
				if point.Gap == metrics.GapNone {
					free = point.Value
				}
			}
		}
		if !s.fleet.builds(node.ID) {
			free += 1 << 50
		}
		if free > most {
			best, most = node, free
		}
	}
	return best, nil
}

// saveDeploy gives the workload a new generation with the image. The manifest can have changed during the build.
func (s deployService) saveDeploy(ctx context.Context, start *pb.DeployStart, expected model.Intent, deploy store.Deploy, commit *newCommit, log []byte) (*pb.DeployResult, error) {
	result := &pb.DeployResult{}
	err := s.change(ctx, start, result, func(tx *store.Tx) ([]string, error) {
		if err := checkStopped(tx, deploy.ID); err != nil {
			return nil, err
		}
		workload, node, err := s.deployable(ctx, tx, start.GetWorkloadId(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		if (expected.Container.Build.BeforeDeploy != nil || workload.Intent.Container.Build.BeforeDeploy != nil) && expected.Generation != workload.Intent.Generation {
			return nil, invalid("the app changed during deployment")
		}
		if commit != nil {
			if sourceOf(workload.Intent) != commit.record.Source {
				return nil, errNewSource
			}
			if err := tx.SaveCommit(commit.record); err != nil {
				return nil, err
			}
		}
		if err := tx.EndDeploy(deploy, log); err != nil {
			return nil, err
		}
		result.CommandSucceeded = deploy.BeforeDeploy == "succeeded"
		result.Image = deploy.Image
		result.JobIds, err = s.setImage(tx, node, workload.Intent, workload.Intent.Generation, deploy.Image, "deploy")
		return imageUsers(tx, node.ID, err)
	})
	return result, err
}

// setImage returns no job when the workload already has the image.
func (s deployService) setImage(tx *store.Tx, node store.Node, intent model.Intent, expected uint64, image, kind string) ([]string, error) {
	return s.setVersion(tx, node, intent, expected, image, intent.Container.Access(), kind)
}

// setVersion returns no job when the workload already has the image and the access.
func (s deployService) setVersion(tx *store.Tx, node store.Node, intent model.Intent, expected uint64, image string, access model.Access, kind string) ([]string, error) {
	job, err := s.changeWorkload(tx, node, intent, expected, workloadChange{kind: kind, edit: func(intent *model.Intent) (bool, error) {
		changed := intent.Container.Image != image || !reflect.DeepEqual(intent.Container.Access(), access)
		*intent = withVersion(*intent, image, access)
		return changed, nil
	}})
	if err != nil || job == "" {
		return nil, err
	}
	stack, err := tx.Stack(intent.Stack)
	if err != nil {
		return nil, err
	}
	return []string{job}, tx.TouchStack(stack.Name, stack.Revision)
}

func withVersion(intent model.Intent, image string, access model.Access) model.Intent {
	container := *intent.Container
	container.Image, container.LAN, container.Ports = image, access.LAN, access.Ports
	intent.Container = &container
	return intent
}

func (s deployService) Rollback(ctx context.Context, request *connect.Request[pb.RollbackRequest]) (*connect.Response[pb.RollbackResponse], error) {
	response := &pb.RollbackResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		workload, node, err := s.deployable(ctx, tx, request.Msg.GetTarget().GetWorkloadId(), store.RoleOperator)
		if err != nil {
			return nil, err
		}
		intent := workload.Intent
		if response.Image, err = rollbackImage(tx, intent, request.Msg.GetImage()); err != nil {
			return nil, err
		}
		response.JobIds, err = s.setImage(tx, node, intent, request.Msg.GetTarget().GetExpectedGeneration(), response.Image, "rollback")
		return imageUsers(tx, node.ID, err)
	})
	return connect.NewResponse(response), err
}

// rollbackImage returns the wanted image, or the one that was deployed before the current one.
func rollbackImage(tx *store.Tx, intent model.Intent, wanted string) (string, error) {
	deploys, err := tx.Deploys(intent.WorkloadID)
	if err != nil {
		return "", err
	}
	name, images := intent.Stack+"/"+intent.Name, store.RollbackImages(deploys)
	if wanted != "" {
		if !slices.Contains(images, wanted) {
			return "", invalid("%s has no such image. `fk deploys %s` lists them", name, name)
		}
		return wanted, nil
	}
	before := slices.Index(images, intent.Container.Image) + 1
	if before == 0 || before >= len(images) {
		return "", invalid("%s has no earlier image", name)
	}
	return images[before], nil
}

// imageKeeper returns the node that keeps the images, or nil. The oldest one wins, so a second one changes nothing.
func imageKeeper(nodes []store.Node) *store.Node {
	var keeper *store.Node
	for index, node := range nodes {
		if node.Approved && node.Information.KeepsImages && (keeper == nil || node.CreatedAt.Before(keeper.CreatedAt)) {
			keeper = &nodes[index]
		}
	}
	return keeper
}

// imageUsers returns the nodes that need to know about a new image: the one that runs it and the one that keeps it.
func imageUsers(tx *store.Tx, nodeID string, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	nodes, err := tx.Nodes()
	if keeper := imageKeeper(nodes); keeper != nil && keeper.ID != nodeID {
		return []string{nodeID, keeper.ID}, err
	}
	return []string{nodeID}, err
}

// imageRegistry tells a node where the images are, and the node that keeps them who may use which.
func (c *Controller) imageRegistry(tx *store.Tx, nodeID string) (*pb.ImageRegistry, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	message := &pb.ImageRegistry{}
	keeper := imageKeeper(nodes)
	if keeper == nil {
		return message, nil
	}
	message.NodeKey, message.Addresses = keeper.Key, keeper.Information.Addresses
	if keeper.ID != nodeID {
		return message, nil
	}
	message.Complete = true
	for _, node := range nodes {
		if node.Approved {
			message.AllowedNodeKeys = append(message.AllowedNodeKeys, node.Key)
			// After a restore, such a node can run an image that this controller forgot.
			message.Complete = message.Complete && node.Epoch == c.epoch
		}
	}
	if message.NeededImages, err = tx.NeededImages(); err != nil {
		return nil, fmt.Errorf("list the needed images: %w", err)
	}
	return message, nil
}
