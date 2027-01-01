package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
)

func (c *cluster) draftTakeover(from device, stack string, ids ...string) (string, error) {
	response, err := from.discovery().DraftTakeover(c.Context(), connect.NewRequest(&pb.DraftTakeoverRequest{Ids: ids, Stack: stack}))
	if err != nil {
		return "", err
	}
	return response.Msg.GetManifest(), nil
}

// TestAdopt takes over a container of compose, controls it and gives it back.
func TestAdopt(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	_, client := newForeignRuntime(t)
	containers, _ := c.addNode("arch", func(options *agent.Options) { options.Observed = []*observe.Runtime{client} })
	containers.AddExisting(model.Instance{RuntimeID: foreignID, WorkloadID: "db", State: model.ObservedRunning, RestartPolicy: "always", ImageDigest: "postgres:17", StartedAt: time.Now()})
	only := func(state model.ObservedState, policy string) func() bool {
		return func() bool {
			found := containers.Of("db")
			return len(found) == 1 && found[0].State == state && found[0].RestartPolicy == policy
		}
	}
	c.waitFor("the container is found", func() bool { return c.discovered() != nil })
	id := c.discovered().GetId()
	if _, err := c.admin.discovery().Observe(t.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}

	_, err := c.draftTakeover(c.deviceWith(pb.Role_ROLE_OPERATOR), "", id)
	wantCode(t, "a takeover by an operator", err, connect.CodePermissionDenied)
	text, err := c.draftTakeover(c.admin, "", id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "name: shop\n") || !strings.Contains(text, "  db:\n") || !strings.Contains(text, "restart: always") {
		t.Fatalf("the draft is\n%s", text)
	}
	plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: text}))
	if err != nil || !strings.Contains(strings.Join(plan.Msg.GetStacks()[0].GetWarnings(), "\n"), "switches off the restart policy always") {
		t.Fatalf("the plan hides the restart policy: %v, %v", plan, err)
	}
	if _, err := c.apply(c.admin, text); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	c.waitFor("only Firekeeper restarts it", only(model.ObservedRunning, "no"))
	if workload := c.workload("shop"); !workload.GetExisting() || workload.GetImage() != "postgres:17" {
		t.Errorf("the workload is %v", workload)
	}
	c.waitLonger("the container is no longer discovered", func() bool { return c.discovered() == nil })

	_, err = c.apply(c.admin, strings.Replace(text, "name: shop\n", "name: other\n", 1))
	wantCode(t, "a second workload with the container", err, connect.CodeInvalidArgument)
	_, err = c.apply(c.admin, manifestOf("shop", "arch", "example/db:1"))
	if err != nil {
		t.Fatalf("another workload in the same stack: %v", err)
	}
	_, err = c.apply(c.admin, strings.Replace(manifestOf("shop", "arch", "example/db:1"), "  web:", "  db:", 1))
	wantCode(t, "a change to a new container", err, connect.CodeInvalidArgument)

	_, err = c.apply(c.admin, strings.Replace(manifestOf("shop", "arch", "example/db:1"), "workloads:", "backup: { target: nas }\nworkloads:", 1))
	if err == nil || !strings.Contains(err.Error(), "existing container") {
		t.Errorf("backups without the data of the existing container: %v", err)
	}

	var db *pb.Workload
	for _, workload := range c.stack("shop").GetWorkloads() {
		if workload.GetExisting() {
			db = workload
		}
	}
	if _, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(db)}})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the container stops", only(model.ObservedStopped, "no"))
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "shop", Workload: "db", Revision: c.stack("shop").GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the container is given back", only(model.ObservedStopped, "always"))
	c.waitLonger("the container is discovered again", func() bool { return c.discovered() != nil })
	if violations := containers.Violations(); len(violations) > 0 {
		t.Error(violations)
	}
}

// A new container can reuse a discovery ID while a person reads the plan.
func TestTakeoverReview(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	runtime, client := newForeignRuntime(t)
	_, stop := c.addNode("first", func(options *agent.Options) { options.Observed = []*observe.Runtime{client} })
	c.waitFor("the Compose project", func() bool { return c.discovered().GetProjectVersion() != "" })
	member := c.discovered()
	viewer := c.deviceWith(pb.Role_ROLE_VIEWER)
	list, err := viewer.discovery().List(t.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
	if err != nil || len(list.Msg.Workloads) != 1 || list.Msg.Workloads[0].CanAdminister || !member.CanAdminister {
		t.Fatalf("wrong discovery permissions: %v %v", list, err)
	}
	request := &pb.DraftTakeoverRequest{Ids: []string{member.Id}, TakeoverVersion: member.ProjectVersion}
	_, err = viewer.discovery().DraftTakeover(t.Context(), connect.NewRequest(request))
	wantCode(t, "review as viewer", err, connect.CodePermissionDenied)
	draft, err := c.admin.discovery().DraftTakeover(t.Context(), connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	plan := &pb.PlanRequest{Manifest: draft.Msg.Manifest, TakeoverVersion: member.ProjectVersion}
	review, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(plan))
	if err != nil || review.Msg.TakeoverVersion != member.ProjectVersion {
		t.Fatalf("review: %v %v", review, err)
	}
	replacement := strings.Repeat("a2", 32)
	edited := &pb.PlanRequest{Manifest: strings.Replace(plan.Manifest, foreignID, replacement, 1), TakeoverVersion: plan.TakeoverVersion}
	_, err = c.admin.stacks().Plan(t.Context(), connect.NewRequest(edited))
	wantCode(t, "edited ID", err, connect.CodeInvalidArgument)
	edited.Manifest = strings.Replace(plan.Manifest, "restart: always", "restart: unless-stopped", 1)
	_, err = c.admin.stacks().Plan(t.Context(), connect.NewRequest(edited))
	wantCode(t, "edited restart policy", err, connect.CodeInvalidArgument)
	runtime.mutex.Lock()
	runtime.runtimeID = replacement
	runtime.mutex.Unlock()
	runtime.set("running")
	c.waitFor("the replacement", func() bool { return c.discovered().GetRuntimeId() == replacement })
	current := c.discovered()
	if current.Id != member.Id || current.TakeoverVersion == member.TakeoverVersion {
		t.Fatal("replacement did not invalidate the review")
	}
	_, err = c.admin.discovery().DraftTakeover(t.Context(), connect.NewRequest(request))
	wantCode(t, "redraft after replacement", err, connect.CodeInvalidArgument)
	_, err = c.admin.stacks().Plan(t.Context(), connect.NewRequest(plan))
	wantCode(t, "replan after replacement", err, connect.CodeInvalidArgument)
	apply := &pb.ApplyRequest{Manifest: plan.Manifest, TakeoverVersion: plan.TakeoverVersion, Change: change()}
	_, err = c.admin.stacks().Apply(t.Context(), connect.NewRequest(apply))
	wantCode(t, "apply after replacement", err, connect.CodeInvalidArgument)
	stop()
	c.waitFor("stale inventory", func() bool { return !c.discovered().GetFresh() })
	if c.discovered().GetProjectVersion() != "" {
		t.Fatal("offline project is eligible")
	}
	_, err = c.draftTakeover(c.admin, "", member.Id)
	wantCode(t, "legacy draft after disconnect", err, connect.CodeInvalidArgument)
	if changes := runtime.changes(); len(changes) > 0 {
		t.Errorf("review changed the runtime: %v", changes)
	}
}
