package tests

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// replaceable is a cluster with the stack web on attic, which any node can replace, and an empty node arch.
type replaceable struct {
	*cluster
	arch, attic *fake.Containers
	directory   string // of the agent on attic
	stopAttic   func()
	stopArch    func()
	id          string
}

const replaceDelay = 2 * time.Second

func newReplaceable(t *testing.T) *replaceable {
	c := &replaceable{cluster: newCluster(t), attic: fake.New()}
	c.stop()
	c.configuration.ReplaceDelay = replaceDelay
	c.startController()
	c.directory = filepath.Join(t.TempDir(), "attic")
	c.enroll("attic", c.directory)
	c.stopAttic = c.startAgent(c.directory, c.attic)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, anywhere("web", "64Mi", "replace_on_unreachable: true\n")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("web", pb.Summary_SUMMARY_RUNNING)
	c.id = c.workload("web").GetId()
	c.arch, c.stopArch = c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	return c
}

func (c *replaceable) waitForReplacement(node string) {
	c.Helper()
	c.waitFor("the stack runs on "+node, func() bool {
		return c.stack("web").GetNode() == node && c.workload("web").GetSummary() == pb.Summary_SUMMARY_RUNNING
	})
}

func (c *replaceable) returnAttic() {
	c.stopAttic = c.startAgent(c.directory, c.attic)
}

// TestReplace loses a node whose containers continue. The node deletes them when it is back, over a restart of the controller.
func TestReplace(t *testing.T) {
	t.Parallel()
	c := newReplaceable(t)
	time.Sleep(2 * replaceDelay)
	if node := c.stack("web").GetNode(); node != "attic" {
		t.Fatalf("the stack left a healthy node for %s", node)
	}
	c.stopAttic()
	c.waitForReplacement("arch")
	if old := c.workload("web").GetOldNodes(); !slices.Equal(old, []string{"attic"}) || len(c.attic.Of(c.id)) != 1 {
		t.Errorf("the old nodes are %v, and attic has %v", old, c.attic.Of(c.id))
	}
	if text := c.eventText("stack.replaced"); !strings.Contains(text, "attic does not answer") {
		t.Errorf("the event says %q", text)
	}

	c.stop()
	c.startController()
	c.returnAttic()
	c.waitFor("attic deletes the old copy", func() bool { return len(c.attic.Of(c.id)) == 0 && len(c.workload("web").GetOldNodes()) == 0 })
	if len(c.arch.Of(c.id)) != 1 || c.stack("web").GetNode() != "arch" {
		t.Errorf("arch has %v, and the stack is on %s", c.arch.Of(c.id), c.stack("web").GetNode())
	}

	// An export has no node, so the same file works on every node.
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "web"}))
	if err != nil || strings.Contains(exported.Msg.GetManifest(), "node:") {
		t.Fatalf("%v\n%s", err, exported.Msg.GetManifest())
	}
	if plan, err := c.plan(c.admin, exported.Msg.GetManifest()); err != nil || plan.GetNode() != "arch" || plan.GetWorkloads()[0].GetChange() != pb.PlannedChange_PLANNED_CHANGE_NONE {
		t.Errorf("%v, %v", plan, err)
	}
}

// TestReplaceTwice brings a stack back to a node that did not delete the old copy yet.
func TestReplaceTwice(t *testing.T) {
	t.Parallel()
	c := newReplaceable(t)
	c.stopAttic()
	c.waitForReplacement("arch")
	c.attic.SetIgnoreStop(c.id)
	c.returnAttic()
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	time.Sleep(2 * replaceDelay)
	c.stopArch()
	c.waitFor("the stack is on attic", func() bool { return c.stack("web").GetNode() == "attic" })
	if old := c.workload("web").GetOldNodes(); !slices.Equal(old, []string{"arch"}) {
		t.Errorf("the old nodes are %v", old)
	}
	c.waitFor("a new container runs on attic", func() bool {
		wanted := c.workload("web").GetGeneration()
		return slices.ContainsFunc(c.attic.Of(c.id), func(instance model.Instance) bool { return instance.Generation == wanted })
	})
}

// TestReplaceRemoved removes a stack while its lost node still runs it.
func TestReplaceRemoved(t *testing.T) {
	t.Parallel()
	c := newReplaceable(t)
	old := c.attic.Of(c.id)
	c.stopAttic()
	c.waitForReplacement("arch")
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "web", Revision: c.stack("web").GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("arch deletes the stack", func() bool { return len(c.arch.Of(c.id)) == 0 })
	c.returnAttic()
	c.waitFor("attic deletes the old copy of a stack that is gone", func() bool { return len(old) == 1 && len(c.attic.Of(c.id)) == 0 })
}

// TestReplaceNowhere loses the only node that can run the stack.
func TestReplaceNowhere(t *testing.T) {
	t.Parallel()
	c := newReplaceable(t)
	large := strings.Replace(manifestOf("ballast", "arch", "web:1"), "64Mi", "6Gi", 1)
	if _, err := c.apply(c.admin, large); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, anywhere("web", "2Gi", "replace_on_unreachable: true\n")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("web", pb.Summary_SUMMARY_RUNNING)
	c.stopAttic()
	c.waitFor("the user learns why", func() bool {
		return strings.Contains(c.eventText("stack.not-replaced"), "arch: the node arch has 8192 MiB")
	})
	c.returnAttic()
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForSummary("web", pb.Summary_SUMMARY_RUNNING)
	if node := c.stack("web").GetNode(); node != "attic" {
		t.Errorf("the stack is on %s", node)
	}
}

// TestReplaceNeedsAdmin asks for the rights on all nodes.
func TestReplaceNeedsAdmin(t *testing.T) {
	t.Parallel()
	c := newReplaceable(t)
	key := newKey(t)
	id, err := enroll(c.cluster, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Node: "attic"}})); err != nil {
		t.Fatal(err)
	}
	keeper := c.device(key)
	_, err = c.apply(keeper, anywhere("mine", "64Mi", "replace_on_unreachable: true\n"))
	wantCode(t, "an admin of one node", err, connect.CodePermissionDenied)
	if _, err := c.apply(keeper, anywhere("mine", "64Mi", "")); err != nil {
		t.Error(err)
	}
}
