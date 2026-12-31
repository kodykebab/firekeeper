package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// anywhere returns a manifest without a node.
func anywhere(stack, memory, more string) string {
	return "apiVersion: firekeeper/v1\nkind: Stack\nname: " + stack + "\nworkloads:\n  web:\n    container: { image: web:1, memory: " + memory + " }\n" + more
}

func (c *cluster) plan(from device, text string) (*pb.StackPlan, error) {
	c.Helper()
	plan, err := from.stacks().Plan(c.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: text}))
	if err != nil {
		return nil, err
	}
	return plan.Msg.GetStacks()[0], nil
}

func TestPlacement(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	_, stopAttic := c.addNode("attic", func(options *agent.Options) { options.Host.MemoryBytes = 32 << 30 })
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	// The stacks of one file share the memory of the nodes. A plan saves nothing.
	pair := anywhere("first", "23Gi", "") + "---\n" + anywhere("second", "6Gi", "")
	both, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: pair}))
	if err != nil || both.Msg.GetStacks()[0].GetNode() != "attic" || both.Msg.GetStacks()[1].GetNode() != "arch" {
		t.Errorf("two stacks that do not fit on one node: %v, %v", both, err)
	}
	wantNode := func(text, node string) {
		t.Helper()
		if _, err := c.apply(c.admin, text); err != nil {
			t.Fatal(err)
		}
		if got := c.workload(strings.Fields(strings.SplitAfter(text, "name: ")[1])[0]).GetNode(); got != node {
			t.Errorf("the stack is on %s, want %s", got, node)
		}
	}
	wantNode(anywhere("large", "20Gi", ""), "attic")
	wantNode(anywhere("small", "1Gi", ""), "attic")
	wantNode(anywhere("next", "4Gi", ""), "attic")
	wantNode(anywhere("other", "1Gi", ""), "arch") // attic has less left now

	// A stack stays where it is, also when another node is better.
	wantNode(anywhere("small", "2Gi", ""), "attic")

	_, err = c.apply(c.admin, anywhere("huge", "30Gi", ""))
	wantCode(t, "a stack that fits nowhere", err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "arch: the node arch has 8192 MiB") || !strings.Contains(err.Error(), "attic: the node attic has 32768 MiB") {
		t.Error(err)
	}

	// The user sees the node before the apply, and gets this one.
	text := anywhere("chosen", "1Gi", "")
	plan, err := c.plan(c.admin, text)
	if err != nil || plan.GetNode() != "arch" || !strings.Contains(plan.GetPlacement(), "MiB of memory free") {
		t.Fatalf("%v, %v", plan, err)
	}
	if _, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(&pb.ApplyRequest{Change: change(), Manifest: text, Revisions: map[string]uint64{"chosen": 0}, Nodes: map[string]string{"chosen": "attic"}})); err != nil {
		t.Fatal(err)
	}
	if node := c.workload("chosen").GetNode(); node != "attic" {
		t.Errorf("the apply ignored the node of the plan and took %s", node)
	}

	// An admin of one node can place a stack only there.
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	keeper := c.device(key)
	_, err = c.plan(keeper, anywhere("mine", "64Mi", ""))
	wantCode(t, "a choice for a viewer", err, connect.CodePermissionDenied)
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Node: "arch"}})); err != nil {
		t.Fatal(err)
	}
	if plan, err := c.plan(keeper, anywhere("mine", "64Mi", "")); err != nil || plan.GetNode() != "arch" {
		t.Errorf("%v, %v", plan, err)
	}

	stopAttic()
	c.waitLonger("attic is gone", func() bool {
		_, err := c.plan(c.admin, anywhere("later", "7Gi", ""))
		return err != nil && strings.Contains(err.Error(), "attic: it is not online")
	})
}

func TestResourceAccounting(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("base")
	c.addNode("spare")
	for _, name := range []string{"base", "spare"} {
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	text := anywhere("notes", "1Gi", "")
	p, err := c.plan(c.admin, text)
	if err != nil || len(p.GetAlternatives()) != 1 || !strings.Contains(p.GetAlternatives()[0], "spare") {
		t.Fatalf("%v: %v", p, err)
	}
	if _, err = c.apply(c.admin, text); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r, err := c.admin.metrics().ListResources(t.Context(), connect.NewRequest(&pb.ListResourcesRequest{Stack: "notes"}))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Msg.GetNodes()) != 2 {
			t.Fatal(r.Msg)
		}
		for _, n := range r.Msg.GetNodes() {
			if n.GetReserveBytes() != 1<<30 || !n.GetOnline() {
				t.Error(n)
			}
			if n.GetNode() == "base" && (n.GetAvailableBytes() != 6<<30 || !strings.Contains(n.GetPlacement(), "Current host")) {
				t.Error(n)
			}
			if n.GetNode() == "spare" && (n.GetAvailableBytes() != 7<<30 || !strings.Contains(n.GetPlacement(), "Can move")) {
				t.Error(n)
			}
		}
	}
}

// TestPlacementAndSleep keeps stacks that run all the time away from a host that sleeps.
func TestPlacementAndSleep(t *testing.T) {
	t.Parallel()
	c, _ := newSleepyCluster(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	for _, arguments := range [][]string{{"node", "test-wake", "attic", "-y"}, {"node", "sleep-after", "attic", "1h", "--ignore", "shop-db-1"}} {
		if output, err := line.command(arguments...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v, %s", arguments, err, output)
		}
	}
	if _, err := c.apply(c.admin, strings.Replace(manifestOf("ballast", "arch", "web:1"), "64Mi", "4Gi", 1)); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ stack, more, node string }{
		{"always", "", "arch"},
		{"idle", "    idle: { freeze_after: 10m }\n", "attic"},
		{"nightly", "    task: { schedule: \"30 3 * * *\" }\n", "attic"},
	} {
		plan, err := c.plan(c.admin, anywhere(test.stack, "64Mi", test.more))
		if err != nil || plan.GetNode() != test.node {
			t.Errorf("%s: %v, %v, want %s", test.stack, plan, err, test.node)
		}
	}
	plan, err := c.plan(c.admin, anywhere("large", "6Gi", ""))
	if err != nil || plan.GetNode() != "attic" || !strings.Contains(plan.GetPlacement(), "its host can no longer sleep") {
		t.Errorf("%v, %v", plan, err)
	}
}

func TestPlacementAndBackups(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t) // nas keeps the backups
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, strings.Replace(manifestOf("ballast", "arch", "web:1"), "64Mi", "4Gi", 1)); err != nil {
		t.Fatal(err)
	}
	for backup, node := range map[string]string{"": "nas", "volumes: { data: {} }\nbackup: { target: disk }\n": "arch"} {
		plan, err := c.plan(c.admin, anywhere("notes", "64Mi", backup))
		if err != nil || plan.GetNode() != node {
			t.Errorf("%q: %v, %v, want %s", backup, plan, err, node)
		}
	}
}
