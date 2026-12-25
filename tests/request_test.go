package tests

import (
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestRepeatedRequests covers acceptance tests A02 and A03.
func TestRepeatedRequests(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	request := &pb.ApplyRequest{Change: change(), Manifest: manifestOf("notes", "arch", "web:1"), Revisions: map[string]uint64{"notes": 0}}
	first, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	c.stop()
	c.startController()
	again, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(request))
	if err != nil || len(again.Msg.GetJobIds()) != 1 || again.Msg.GetJobIds()[0] != first.Msg.GetJobIds()[0] {
		t.Errorf("the repeat: %v, %v", again, err)
	}
	found, err := c.admin.jobs().GetRequest(t.Context(), connect.NewRequest(&pb.GetRequestRequest{RequestId: request.GetChange().GetRequestId()}))
	if err != nil || !found.Msg.GetFound() || found.Msg.GetJobIds()[0] != first.Msg.GetJobIds()[0] {
		t.Errorf("the saved request: %v, %v", found, err)
	}
	if generation := c.workload("notes").GetGeneration(); generation != 1 {
		t.Errorf("generation %d", generation)
	}
	request.Manifest = manifestOf("notes", "arch", "web:2")
	_, err = c.admin.stacks().Apply(t.Context(), connect.NewRequest(request))
	wantCode(t, "another request with the same ID", err, connect.CodeAlreadyExists)

	// Two devices saw the same plan. The second one gets a conflict.
	second := c.deviceWith(pb.Role_ROLE_ADMIN)
	stale := map[string]uint64{"notes": 1}
	if _, err := second.stacks().Apply(t.Context(), connect.NewRequest(&pb.ApplyRequest{Change: change(), Manifest: request.GetManifest(), Revisions: stale})); err != nil {
		t.Fatal(err)
	}
	_, err = c.admin.stacks().Apply(t.Context(), connect.NewRequest(&pb.ApplyRequest{Change: change(), Manifest: manifestOf("notes", "arch", "web:3"), Revisions: stale}))
	wantCode(t, "an apply on an old plan", err, connect.CodeAborted)
}

func TestOfflineNodeWaits(t *testing.T) {
	c := newCluster(t)
	_, stopAgent := c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	stopAgent()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_STALE)
	applied, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1"))
	if err != nil || len(applied.GetOfflineNodes()) != 1 || len(applied.GetJobIds()) != 1 {
		t.Fatalf("apply: %v, %v", applied, err)
	}
	if got := c.workload("notes"); got.GetSummary() != pb.Summary_SUMMARY_WAITING || got.GetFresh() {
		t.Errorf("workload: %v", got)
	}
}

func TestPlanRefusals(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	head := "apiVersion: firekeeper/v1\nkind: Stack\nname: a\nnode: arch\nworkloads:\n"
	for name, text := range map[string]string{
		"unknown node":   manifestOf("a", "mars", "web"),
		"too much":       head + "  web:\n    container: { image: web, memory: 9Gi }\n",
		"same host port": head + "  web:\n    container: { image: web, memory: 8Mi, ports: [{ container: 80, host: 80 }] }\n  api:\n    container: { image: web, memory: 8Mi, ports: [{ container: 81, host: 80 }] }\n",
		"missing secret": head + "  web:\n    container: { image: web, memory: 8Mi, env: { KEY: { secret: nothing } } }\n",
	} {
		_, err := c.apply(c.admin, text)
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
}
