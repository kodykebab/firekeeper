package tests

import (
	"strings"
	"testing"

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

func TestDrainBackupHost(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	result, err := c.admin.metrics().PlanDrain(t.Context(), connect.NewRequest(&pb.PlanDrainRequest{Node: "nas"}))
	if err != nil || !strings.Contains(strings.Join(result.Msg.Blockers, " "), "backups of the target disk") {
		t.Fatal(result, err)
	}
}
