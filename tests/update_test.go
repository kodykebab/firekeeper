package tests

import (
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const oldNtfy = "docker.io/binwiederhier/ntfy:v2.1.0"

func (c *backupCluster) applyNtfy(backup string) {
	c.Helper()
	if _, err := c.apply(c.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: notes\nnode: arch\n"+backup+
		"volumes:\n  ntfy-data: { directory: "+c.data+", filesystem: "+testFilesystem+" }\n"+
		"workloads:\n  ntfy:\n    container:\n      image: "+oldNtfy+"\n      memory: 64Mi\n"+
		"      mounts:\n        - { volume: ntfy-data, path: /var/lib/ntfy }\n    health: { tcp: 80, interval: 1s }\n"); err != nil {
		c.Fatal(err)
	}
	c.arch.containers.ServeHTTP(c.workload("notes").GetId(), 200)
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
}

func (c *cluster) update() *pb.AppUpdate {
	c.Helper()
	response, err := c.admin.catalog().ListUpdates(c.Context(), connect.NewRequest(&pb.ListUpdatesRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	if len(response.Msg.GetUpdates()) != 1 {
		c.Fatalf("the updates are %v", response.Msg.GetUpdates())
	}
	return response.Msg.GetUpdates()[0]
}

func (c *cluster) startUpdate(from device, withoutBackup bool) error {
	c.Helper()
	update := c.update()
	_, err := from.catalog().StartUpdate(c.Context(), connect.NewRequest(&pb.StartUpdateRequest{
		Change: change(), Stack: update.GetStack(), App: update.GetApp(), To: update.GetTo(), WithoutBackup: withoutBackup,
	}))
	return err
}

func (c *cluster) waitForUpdate(want pb.UpdateState) *pb.AppUpdate {
	c.Helper()
	c.waitLonger("the update is "+want.String(), func() bool { return c.update().GetState() == want })
	return c.update()
}

// TestUpdate takes a backup, starts the new version and waits until it is healthy, over a restart of the controller.
func TestUpdate(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.applyNtfy("backup: { target: disk }\n")
	c.waitForBackups(1)
	if update := c.update(); update.GetState() != pb.UpdateState_UPDATE_STATE_AVAILABLE || update.GetFrom() != "v2.1.0" || update.GetMajor() || update.GetWithoutBackup() {
		t.Fatalf("the update is %v", update)
	}
	wantCode(t, "an update by an operator", c.startUpdate(c.deviceWith(pb.Role_ROLE_OPERATOR), false), connect.CodePermissionDenied)
	if err := c.startUpdate(c.admin, false); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "a second update at once", c.startUpdate(c.admin, false), connect.CodeFailedPrecondition)
	c.stop()
	c.startController()
	c.waitForUpdate(pb.UpdateState_UPDATE_STATE_SUCCEEDED)
	if image := c.workload("notes").GetImage(); !strings.Contains(image, "/ntfy:v2.") || strings.HasPrefix(image, oldNtfy) {
		t.Errorf("the image is %s", image)
	}
	c.waitForBackups(2)
}

// TestUpdateReturns lets the new version destroy its data and crash. The old version and its data come back.
func TestUpdateReturns(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.applyNtfy("backup: { target: disk }\n")
	c.waitForBackups(1)
	if err := c.startUpdate(c.admin, false); err != nil {
		t.Fatal(err)
	}
	id := c.workload("notes").GetId()
	newVersion := func() bool {
		instances := c.arch.containers.Of(id)
		return len(instances) == 1 && instances[0].State == model.ObservedRunning && !strings.HasPrefix(instances[0].ImageDigest, oldNtfy)
	}
	// One good health check would complete the update before the first crash.
	c.arch.containers.ServeHTTP(id, 500)
	var destroyed atomic.Bool
	c.waitLonger("the update gives up", func() bool {
		if newVersion() {
			if !destroyed.Swap(true) {
				c.write("destroyed")
			}
			c.arch.containers.Crash(id)
		} else if destroyed.Load() {
			c.arch.containers.ServeHTTP(id, 200)
		}
		return c.update().GetState() == pb.UpdateState_UPDATE_STATE_FAILED
	})
	if problem := c.update().GetError(); !destroyed.Load() || !strings.Contains(problem, "CRASH_LOOP") || !strings.Contains(problem, "its data are back") {
		t.Errorf("destroyed %v, the update says %q", destroyed.Load(), problem)
	}
	c.wantFile(c.data+"/note", "first")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if image := c.workload("notes").GetImage(); !strings.HasPrefix(image, oldNtfy) {
		t.Errorf("the image is %s", image)
	}
}

// TestUpdateChangesNothing covers a failed backup, a stack without backups, and somebody else's change.
func TestUpdateChangesNothing(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.applyNtfy("backup: { target: disk }\n")
	c.waitForBackups(1)
	c.nas.stop()
	if err := c.startUpdate(c.admin, false); err != nil {
		t.Fatal(err)
	}
	if update := c.waitForUpdate(pb.UpdateState_UPDATE_STATE_FAILED); !strings.Contains(update.GetError(), "nothing changed") || c.workload("notes").GetGeneration() != 1 {
		t.Errorf("after a failed backup: %v", update)
	}

	c.applyNtfy("")
	wantCode(t, "an update without a way back", c.startUpdate(c.admin, false), connect.CodeInvalidArgument)
	if err := c.startUpdate(c.admin, true); err != nil {
		t.Fatal(err)
	}
	c.applyNtfy("")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if update := c.waitForUpdate(pb.UpdateState_UPDATE_STATE_FAILED); !strings.Contains(update.GetError(), "somebody changed") {
		t.Errorf("after another change: %v", update)
	}
}
