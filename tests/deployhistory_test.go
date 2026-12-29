package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (d device) deployLog(ctx context.Context, id string) (string, error) {
	stream, err := d.deploys().StreamDeployLog(ctx, connect.NewRequest(&pb.StreamDeployLogRequest{DeployId: id}))
	if err != nil {
		return "", err
	}
	defer stream.Close()
	var log strings.Builder
	for stream.Receive() {
		log.Write(stream.Msg().GetLog())
	}
	return log.String(), stream.Err()
}

// history returns the deploys of a workload, or of all workloads for an empty ID.
func (c *cluster) history(from device, workloadID string) []*pb.Deploy {
	c.Helper()
	list, err := from.deploys().List(c.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: workloadID}))
	if err != nil {
		c.Fatal(err)
	}
	return list.Msg.GetDeploys()
}

func TestDeployHistory(t *testing.T) {
	c, id, containers, _ := newApp(t)
	if _, _, err := c.deploy(t.Context(), c.admin, id, "", "broken"); err == nil {
		t.Fatal("the broken source was deployed")
	}
	failed := c.history(c.admin, id)
	if len(failed) != 1 || failed[0].GetState() != pb.DeployState_DEPLOY_STATE_FAILED || failed[0].GetProblem() != "the build failed" || failed[0].GetNode() != "arch" || failed[0].GetEndedAt() == nil {
		t.Fatalf("the failed deploy is %v", failed)
	}
	if log, err := c.admin.deployLog(t.Context(), failed[0].GetId()); err != nil || !strings.Contains(log, "building Dockerfile") {
		t.Errorf("the log of the failed deploy is %q, %v", log, err)
	}

	// A build that runs shows its log, and another person can stop it.
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "build" {
			return fake.Outcome{Delay: time.Minute}
		}
		return fake.Outcome{}
	})
	ended := make(chan error, 1)
	go func() {
		_, _, err := c.deploy(t.Context(), c.admin, id, "", "slow")
		ended <- err
	}()
	c.waitFor("a build that runs", func() bool {
		return c.history(c.admin, id)[0].GetState() == pb.DeployState_DEPLOY_STATE_RUNNING
	})
	running := c.history(c.admin, "")[0]
	if running.GetStack() != "shop" || running.GetWorkload() != "web" || running.GetWorkloadId() != id {
		t.Errorf("the newest deploy of all apps is %v", running)
	}
	followed := make(chan string, 1)
	go func() {
		log, _ := c.admin.deployLog(t.Context(), running.GetId())
		followed <- log
	}()
	viewer := c.deviceWith(pb.Role_ROLE_VIEWER)
	_, err := viewer.deployLog(t.Context(), running.GetId())
	wantCode(t, "a viewer reads the log", err, connect.CodePermissionDenied)
	if len(c.history(viewer, "")) != 2 {
		t.Error("a viewer does not see the deploys")
	}
	operator := c.deviceWith(pb.Role_ROLE_OPERATOR)
	for range 2 { // a repeat after a lost reply does no harm
		if _, err := operator.deploys().StopDeploy(t.Context(), connect.NewRequest(&pb.StopDeployRequest{DeployId: running.GetId()})); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-ended:
		wantCode(t, "a stopped build", err, connect.CodeAborted)
	case <-time.After(10 * time.Second):
		t.Fatal("the build does not stop")
	}
	if log := <-followed; !strings.Contains(log, "building Dockerfile") {
		t.Errorf("the log of the running build is %q", log)
	}
	if stopped := c.history(c.admin, id)[0]; stopped.GetState() != pb.DeployState_DEPLOY_STATE_STOPPED || !strings.HasSuffix(stopped.GetProblem(), "stopped this build") {
		t.Errorf("the stopped deploy is %v", stopped)
	}

	// The next build is free to start.
	containers.SetPlan(nil)
	c.waitFor("the end of the stopped build on the node", func() bool {
		_, _, err := c.deploy(t.Context(), c.admin, id, "", "good")
		return err == nil
	})
	if newest := c.history(c.admin, id)[0]; newest.GetState() != pb.DeployState_DEPLOY_STATE_SUCCEEDED || !newest.GetCurrent() || newest.GetCanRollBack() {
		t.Errorf("the good deploy is %v", newest)
	}
}
