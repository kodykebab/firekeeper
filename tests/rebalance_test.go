package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestRebalancePlan(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	for _, name := range []string{"alpha", "beta", "delta", "gamma"} {
		if _, err := c.apply(c.admin, anywhere(name, "1Gi", "node: base\n")); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(strategy string) *pb.PlanRebalanceResponse {
		t.Helper()
		p, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: strategy}))
		if err != nil {
			t.Fatal(err)
		}
		return p.Msg
	}
	if got := plan(""); len(got.Steps) != 0 || got.Strategy != "balanced" {
		t.Fatal(got)
	}
	p := plan("spread")
	if len(p.Steps) != 2 || p.Steps[0].Stack != "alpha" || p.Steps[1].Stack != "beta" || p.Steps[1].DestinationAfterBytes != 5<<30 || p.Steps[1].SourceAfterBytes != 5<<30 || !proto.Equal(p, plan("spread")) {
		t.Fatalf("cumulative plan: %v", p)
	}
	if c.workload("alpha").GetNode() != "base" {
		t.Fatal("plan changed stack")
	}
	if got := plan("consolidate"); len(got.Steps) > 0 {
		t.Fatal(got)
	}
	if _, err := c.apply(c.admin, anywhere("extra", "3Gi", "node: spare\n")); err != nil {
		t.Fatal(err)
	}
	if got := plan("consolidate"); len(got.Steps) != 0 || !strings.Contains(strings.Join(got.Skipped, " "), "extra") {
		t.Fatal(got)
	}
	if _, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "bad"})); err == nil {
		t.Fatal("accepted bad strategy")
	}
}

func TestRebalanceConstraints(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	for _, name := range []string{"api", "data", "notes", "www"} {
		node := "base"
		if name == "www" {
			node = "spare"
		}
		text := anywhere(name, "1Gi", "node: "+node+"\n")
		if name == "www" || name == "api" {
			text = strings.Replace(text, "memory: 1Gi", "memory: 1Gi, ports: [{ container: 80, host: 8080 }]", 1)
		}
		if _, err := c.apply(c.admin, text); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "consolidate"}))
	if err != nil || len(plan.Msg.Steps) != 0 || !strings.Contains(strings.Join(plan.Msg.Skipped, " "), "8080") {
		t.Fatalf("port conflict: %v, %v", plan, err)
	}
	if _, err := c.apply(c.admin, anywhere("www", "2Gi", "node: spare\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, anywhere("zulu", "2Gi", "node: spare\n")); err != nil {
		t.Fatal(err)
	}
	plan, err = c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "consolidate"}))
	if err != nil || len(plan.Msg.Steps) != 1 || plan.Msg.Steps[0].DestinationAfterBytes != 2<<30 {
		t.Fatalf("second move would consume the reserve: %v, %v", plan, err)
	}
}
