package tests

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostTwoRuntimes uses two runtimes of one machine as two nodes. It moves an app with its data, and then loses a node
// whose container continues.
func TestHostTwoRuntimes(t *testing.T) {
	socket, second := runtimeSocket(t), os.Getenv("FIREKEEPER_TEST_SECOND_RUNTIME")
	if second == "" {
		t.Skip("FIREKEEPER_TEST_SECOND_RUNTIME is not set")
	}
	t.Parallel()
	c := newCluster(t)
	c.stop()
	c.configuration.ReplaceDelay = 5 * time.Second
	c.startController()
	arch, attic := newHostIn(c, socket, ""), &host{cluster: c, socket: second}
	attic.join("attic", second, "")

	target := arch.directoryFor("target")
	uuid, err := volume.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.backups().SetBackupTarget(t.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: "arch", Directory: target, FilesystemUuid: uuid}},
	}})); err != nil {
		t.Fatal(err)
	}
	arch.applyWorkloads("volumes: { data: {} }\nbackup: { target: disk }\n", shell("app", countingApp, ", mounts: [{ volume: data, path: /data }]"))
	c.waitForSummary(arch.name, pb.Summary_SUMMARY_RUNNING)
	for _, step := range []struct {
		from, to *host
		node     string
	}{{arch, attic, "attic"}, {attic, arch, "arch"}} {
		data := func(h *host) string { return filepath.Join(h.volumes, h.name, "data") }
		step.from.appCounts(data(step.from))
		started := time.Now()
		if _, err := c.admin.stacks().StartMove(t.Context(), connect.NewRequest(&pb.StartMoveRequest{Change: change(), Stack: arch.name, Node: step.node, Revision: c.stack(arch.name).GetRevision()})); err != nil {
			t.Fatal(err)
		}
		c.waitLonger("the move ends", func() bool { return c.stack(arch.name).GetMove().GetState() >= pb.MoveState_MOVE_STATE_SUCCEEDED })
		if move := c.stack(arch.name).GetMove(); move.GetState() != pb.MoveState_MOVE_STATE_SUCCEEDED || len(step.from.instances()) != 0 {
			t.Fatalf("the move to %s: %v", step.node, move)
		}
		t.Logf("the move to %s took %s", step.node, time.Since(started).Round(100*time.Millisecond))
		step.to.appCounts(data(step.to))
		if last, now := step.from.number(filepath.Join(data(step.from), "second")), step.to.number(filepath.Join(data(step.to), "second")); now < last {
			t.Errorf("the app counts from %d on the new node, and it was at %d", now, last)
		}
	}
	c.removeStack(arch.name)

	if _, err := c.apply(c.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: "+arch.name+"\nreplace_on_unreachable: true\nworkloads:\n"+
		shell("app", "trap 'exit 0' TERM; while :; do sleep 0.1; done", "")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary(arch.name, pb.Summary_SUMMARY_RUNNING)
	lost, other := arch, attic
	if arch.only().GetNode() == "attic" {
		lost, other = attic, arch
	}
	lost.kill()
	c.waitFor("both nodes have a copy", func() bool { return len(lost.instances()) == 1 && len(other.instances()) == 1 })
	c.waitForSummary(arch.name, pb.Summary_SUMMARY_RUNNING)
	lost.start()
	c.waitFor("the lost node deletes its copy", func() bool { return len(lost.instances()) == 0 && len(arch.only().GetOldNodes()) == 0 })
	if len(other.instances()) != 1 {
		t.Errorf("the new node has %v", other.instances())
	}
}
