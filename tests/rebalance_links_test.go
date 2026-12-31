package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestRebalanceLinks(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, node := range []string{"base", "spare"} {
		c.addNode(node)
		c.waitForNode(node, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	apply := func(name, target string) {
		t.Helper()
		text := anywhere(name, "128Mi", "node: base\n")
		if target != "" {
			text += "links: { service: { workload: " + target + "/web, port: 8080 } }\n"
		}
		if _, err := c.apply(c.admin, text); err != nil {
			t.Fatal(err)
		}
	}
	apply("a", "missing")
	apply("b", "")
	apply("c", "b")
	apply("d", "")
	p, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "spread"}))
	if err != nil {
		t.Fatal(err)
	}
	plan := p.Msg
	if len(plan.Steps) != 2 || plan.Steps[0].Stack != "b" || plan.Steps[1].Stack != "c" || !strings.Contains(strings.Join(plan.Skipped, " "), "has no target") {
		t.Fatal(plan)
	}
	if !strings.Contains(strings.Join(plan.Steps[0].Warnings, " "), "c loses") || !strings.Contains(strings.Join(plan.Steps[1].Warnings, " "), "reconnects to b/web") {
		t.Fatal(plan)
	}
}
