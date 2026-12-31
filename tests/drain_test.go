package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestDrainPreview(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "east", "west"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	for _, name := range []string{"alpha", "beta"} {
		if _, err := c.apply(c.admin, anywhere(name, "1Gi", "node: base\n")); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(name, pb.Summary_SUMMARY_RUNNING)
	}
	preview := func(destinations map[string]string) *pb.PlanDrainResponse {
		response, err := c.admin.metrics().PlanDrain(t.Context(), connect.NewRequest(&pb.PlanDrainRequest{Node: "base", Destinations: destinations}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	result := preview(map[string]string{"alpha": "west", "beta": "west"})
	if len(result.Blockers) != 0 || len(result.Plan.Steps) != 2 {
		t.Fatal(result)
	}
	first, second := result.Plan.Steps[0], result.Plan.Steps[1]
	if first.To != "west" || second.To != "west" || second.DestinationBeforeBytes != first.DestinationAfterBytes || c.stack("alpha").Node != "base" {
		t.Fatal(result)
	}
	if got := preview(map[string]string{"alpha": "base"}); len(got.Blockers) != 1 {
		t.Fatal(got)
	}
	if _, err := c.admin.metrics().SetPlacement(t.Context(), connect.NewRequest(&pb.SetPlacementRequest{Change: change(), Node: "base", Label: "zone", Value: "one"})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, anywhere("pinned", "1Gi", "node: base\nplacement: { require: { zone: one } }\n")); err != nil {
		t.Fatal(err)
	}
	if got := preview(nil); !strings.Contains(strings.Join(got.Blockers, " "), "zone") {
		t.Fatal(got)
	}
}

func TestDrainCommand(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	for _, name := range []string{"alpha", "beta"} {
		if _, err := c.apply(c.admin, anywhere(name, "1Gi", "node: base\n")); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(name, pb.Summary_SUMMARY_RUNNING)
	}
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(args ...string) string {
		t.Helper()
		out, err := line.commandWithin(90*time.Second, append([]string{"node"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", args, err, out)
		}
		return string(out)
	}
	run("drain", "base", "--yes")
	if c.stack("alpha").GetMove() != nil {
		t.Fatal("preview started move")
	}
	plan, err := c.admin.metrics().PlanDrain(t.Context(), connect.NewRequest(&pb.PlanDrainRequest{Node: "base"}))
	if err != nil {
		t.Fatal(err)
	}
	finish := func() error {
		_, err := c.admin.nodes().FinishDrain(t.Context(), connect.NewRequest(&pb.FinishDrainRequest{Change: change(), NodeId: plan.Msg.NodeId, Completed: plan.Msg.Plan.Steps}))
		return err
	}
	if err := finish(); err == nil {
		t.Fatal("held occupied node")
	}
	run("drain", "base", "--apply", "--yes", "--to", "alpha=spare")
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if got := run("maintenance", "base"); !strings.Contains(got, "hold active") {
		t.Fatal(got)
	}
	for _, name := range []string{"alpha", "beta"} {
		if c.stack(name).Node != "spare" {
			t.Fatal(c.stack(name))
		}
	}
	if _, err := c.apply(c.admin, anywhere("arrival", "1Gi", "node: base\n")); err == nil {
		t.Fatal("placed on held node")
	}
	run("resume", "base")
	if c.stack("alpha").Node != "spare" {
		t.Fatal("resume moved stack")
	}
	if _, err := c.apply(c.admin, anywhere("arrival", "1Gi", "node: base\n")); err != nil {
		t.Fatal(err)
	}
	if err := finish(); err == nil {
		t.Fatal("stale finish accepted")
	}
}

func TestDrainBackupHost(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	result, err := c.admin.metrics().PlanDrain(t.Context(), connect.NewRequest(&pb.PlanDrainRequest{Node: "nas"}))
	if err != nil || !strings.Contains(strings.Join(result.Msg.Blockers, " "), "backups of the target disk") {
		t.Fatal(result, err)
	}
}
