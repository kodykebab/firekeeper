package tests

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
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

func TestRebalanceApply(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	base, _ := c.addNode("base")
	c.addNode("spare")
	for _, node := range []string{"base", "spare"} {
		c.waitForNode(node, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		if _, err := c.apply(c.admin, anywhere(name, "1Gi", "node: base\n")); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(name, pb.Summary_SUMMARY_RUNNING)
	}
	preview := func() []*pb.RebalanceStep {
		t.Helper()
		p, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "spread"}))
		if err != nil || len(p.Msg.Steps) != 2 {
			t.Fatalf("%v %v", p, err)
		}
		return p.Msg.Steps
	}
	steps := preview()
	start := func(r *pb.StartRebalanceStepRequest) error {
		_, err := c.admin.metrics().StartRebalanceStep(t.Context(), connect.NewRequest(r))
		return err
	}
	req := func(n int) *pb.StartRebalanceStepRequest {
		return &pb.StartRebalanceStepRequest{Change: change(), Strategy: "spread", Step: steps[n], Completed: steps[:n]}
	}
	if err := start(req(1)); err == nil {
		t.Fatal("accepted out of order")
	}
	if _, err := c.admin.metrics().SetPlacement(t.Context(), connect.NewRequest(&pb.SetPlacementRequest{Change: change(), Node: "spare", Label: "drive", Value: "flash"})); err != nil {
		t.Fatal(err)
	}
	if err := start(req(0)); err == nil {
		t.Fatal("accepted changed labels")
	}
	steps = preview()
	for n, step := range steps {
		request := req(n)
		if n == 0 {
			id := c.workload(step.Stack).GetId()
			base.SetIgnoreStop(id)
			other := proto.Clone(req(n)).(*pb.StartRebalanceStepRequest)
			result := make(chan error, 1)
			go func() { result <- start(other) }()
			first, second := start(request), <-result
			if (first == nil) == (second == nil) {
				t.Fatalf("two concurrent approvals: %v, %v", first, second)
			}
			if second == nil {
				request = other
			}
			c.waitFor("in-flight move", func() bool { return c.stack(step.Stack).GetMove().GetState() == pb.MoveState_MOVE_STATE_STOPPING })
			if err := start(req(1)); err == nil {
				t.Fatal("second move started too soon")
			}
			c.stop()
			c.startController()
			c.waitForNode("base", pb.Connectivity_CONNECTIVITY_ONLINE)
			c.waitForNode("spare", pb.Connectivity_CONNECTIVITY_ONLINE)
			c.waitLonger("old container exits", func() bool {
				base.Crash(id)
				return c.stack(step.Stack).GetMove().GetState() != pb.MoveState_MOVE_STATE_STOPPING
			})
		} else if err := start(request); err != nil {
			t.Fatal(err)
		}
		if err := start(request); err != nil {
			t.Fatal("lost reply", err)
		}
		c.waitLonger("reviewed move completes", func() bool { return c.stack(step.Stack).GetMove().GetState() == pb.MoveState_MOVE_STATE_SUCCEEDED })
		if c.stack(step.Stack).GetNode() != "spare" {
			t.Fatal("wrong destination")
		}
		if err := start(req(n)); err == nil {
			t.Fatal("stale step moved twice")
		}
	}
}

func TestRebalanceCommand(t *testing.T) {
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
	for _, args := range [][]string{{"resources"}, {"placement", "explain", "alpha"}, {"insights", "--explain"}, {"rebalance", "--strategy", "spread", "--yes"}} {
		if out, err := line.command(args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", args, err, out)
		}
	}
	if c.stack("alpha").GetMove() != nil {
		t.Fatal("preview started a move")
	}
	if out, err := line.command("rebalance", "--strategy", "spread", "--apply", "--yes").CombinedOutput(); err != nil || c.stack("alpha").GetNode() != "spare" {
		t.Fatalf("apply: %v %s", err, out)
	}
}

func TestRebalanceVolume(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	c.attic.containers.ServeHTTP(c.id, 200)
	for name, node := range map[string]string{"worker": "arch", "first": "attic", "second": "attic"} {
		if _, err := c.apply(c.admin, anywhere(name, "128Mi", "node: "+node+"\n")); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(name, pb.Summary_SUMMARY_RUNNING)
	}
	plan := func() *pb.PlanRebalanceResponse {
		t.Helper()
		p, err := c.admin.metrics().PlanRebalance(t.Context(), connect.NewRequest(&pb.PlanRebalanceRequest{Strategy: "consolidate"}))
		if err != nil {
			t.Fatal(err)
		}
		return p.Msg
	}
	c.waitLonger("the initial backup check finishes", func() bool {
		state := c.state()
		return state.GetCheck() != nil && state.GetRunning() == pb.BackupAction_BACKUP_ACTION_UNSPECIFIED
	})
	// Hosts that report live mount capacity can plan before the first hourly reading.
	initial := plan()
	if (len(initial.Steps) == 0 || initial.Steps[0].Stack != "notes") && !strings.Contains(strings.Join(initial.Skipped, " "), "unknown disk space") {
		t.Fatalf("unexpected blocker: %v", initial)
	}
	node := c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE).GetId()
	c.stop()
	c.changeDatabase("metrics.db", func(db *sql.DB) error {
		// The test volume can live on a separate /tmp mount.
		mount, _ := volume.Storage(c.attic.volumes())
		if mount == "" {
			mount = "/"
		}
		sample := metrics.Frame{metrics.Node: {"disk.free:" + mount: metrics.Value(40e9), "disk.total:" + mount: metrics.Value(100e9)}}
		data, err := sample.Encode()
		if err != nil {
			return err
		}
		_, err = db.Exec("INSERT OR REPLACE INTO averages VALUES (3600, ?, ?, ?)", node, time.Now().Truncate(time.Hour).Add(-time.Hour).Unix(), data)
		return err
	})
	c.startController()
	for _, name := range []string{"arch", "nas", "attic"} {
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	ready := plan()
	if len(ready.Steps) != 2 || ready.Steps[0].Stack != "notes" || ready.Steps[0].CopyBytes <= 0 {
		t.Fatal(ready)
	}
	c.write("saved after preview")
	for n, step := range ready.Steps {
		r := &pb.StartRebalanceStepRequest{Change: change(), Strategy: ready.Strategy, Step: step, Completed: ready.Steps[:n]}
		if _, err := c.admin.metrics().StartRebalanceStep(t.Context(), connect.NewRequest(r)); err != nil {
			t.Fatal(err)
		}
		c.waitLonger("move "+step.Stack, func() bool {
			m := c.stack(step.Stack).GetMove()
			if m.GetState() == pb.MoveState_MOVE_STATE_FAILED {
				t.Fatal(m)
			}
			return m.GetState() == pb.MoveState_MOVE_STATE_SUCCEEDED
		})
	}
	c.wantNote("attic", filepath.Join(c.attic.volumes(), "notes", "data"), "saved after preview")
	c.wantFile(c.data+"/note", "saved after preview")
}
