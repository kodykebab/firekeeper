package tests

import (
	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"strings"
	"testing"
)

func TestPlacementRules(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	set := func(r *pb.SetPlacementRequest) {
		t.Helper()
		for range 2 {
			if _, err := c.admin.metrics().SetPlacement(t.Context(), connect.NewRequest(r)); err != nil {
				t.Fatal(err)
			}
		}
	}
	set(&pb.SetPlacementRequest{Change: change(), Node: "base", Label: "storage", Value: "nvme"})
	if _, err := c.apply(c.admin, anywhere("db", "1Gi", "")); err != nil {
		t.Fatal(err)
	}
	text := func(rules string) string { return anywhere("app", "128Mi", "") + "placement: { " + rules + " }\n" }
	set(&pb.SetPlacementRequest{Change: change(), Strategy: "consolidate"})
	for rules, want := range map[string]string{"": "base", "strategy: balanced": "spare", "strategy: spread": "spare", "strategy: spread, prefer_with: [db]": "base", "avoid_with: [db]": "spare", "strategy: balanced, prefer: { storage: nvme }": "base"} {
		p, err := c.plan(c.admin, text(rules))
		if err != nil || p.GetNode() != want {
			t.Errorf("%s: %v %v", rules, p, err)
		}
	}
	pinned := text("require: { storage: nvme }")
	_, err := c.plan(c.admin, pinned+"node: spare\n")
	wantCode(t, "requirement on explicit node", err, connect.CodeInvalidArgument)
	if _, err := c.apply(c.admin, pinned); err != nil {
		t.Fatal(err)
	}
	_, err = c.admin.stacks().PlanMove(t.Context(), connect.NewRequest(&pb.PlanMoveRequest{Stack: "app", Node: "spare"}))
	wantCode(t, "required label after save", err, connect.CodeInvalidArgument)
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "app"}))
	if err != nil || !strings.Contains(exported.Msg.GetManifest(), "storage: nvme") {
		t.Fatalf("export: %v %v", exported, err)
	}
	set(&pb.SetPlacementRequest{Change: change(), Node: "base", Label: "storage"})
	if _, err := c.plan(c.admin, pinned); err == nil {
		t.Fatal("missing required label accepted")
	}
	if got := c.workload("app").GetNode(); got != "base" {
		t.Fatal(got)
	}
}
