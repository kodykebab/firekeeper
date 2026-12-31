package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (c *backupCluster) checkBackup() string {
	c.Helper()
	response, err := c.admin.backups().CheckBackup(c.Context(), connect.NewRequest(&pb.CheckBackupRequest{Change: change(), Stack: "notes"}))
	if err != nil {
		c.Fatal(err)
	}
	return c.finish(response.Msg.GetRequestId(), nil)
}

func (c *backupCluster) checkRuns() bool {
	return c.state().GetRunning() == pb.BackupAction_BACKUP_ACTION_CHECK && len(c.arch.containers.Copies()) == 1
}

// wantClean checks that nothing of a check is left.
func (c *backupCluster) wantClean() {
	c.Helper()
	if _, err := os.Stat(filepath.Join(c.arch.volumes(), ".check")); !os.IsNotExist(err) || len(c.arch.containers.Copies()) > 0 {
		c.Errorf("left over: %v, copies %v", err, c.arch.containers.Copies())
	}
}

func TestBackupCheck(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)

	c.waitLonger("the first check", c.checkRuns)
	for _, volumes := range c.arch.containers.Copies() {
		if volumes[0].Directory == c.data {
			t.Error("the copy uses the volume of the app")
		}
		c.wantFile(filepath.Join(volumes[0].Directory, "note"), "first")
	}
	// The agent dies during the check, and the next one starts again from the beginning.
	c.arch.stop()
	c.start(c.arch)
	c.waitLonger("the end of the check", func() bool { return c.state().GetCheck() != nil })
	first := c.state()
	if check := first.GetCheck(); check.GetError() != "" || check.GetBackupId() != first.GetBackups()[0].GetId() {
		t.Errorf("the check is %v", check)
	}
	report, err := c.admin.backups().ListBackups(c.Context(), connect.NewRequest(&pb.ListBackupsRequest{Recovery: true}))
	if err != nil {
		t.Fatal(err)
	}
	if report.Msg.Snapshot == nil || len(report.Msg.Stacks) != 1 || !report.Msg.Stacks[0].GetProtection().GetChecked() || !report.Msg.Stacks[0].GetProtection().GetCanDrill() {
		t.Fatalf("recovery after restart: %v", report.Msg)
	}
	c.wantClean()

	// Only a request tries the same backup again.
	id := c.workload("notes").GetId()
	c.arch.containers.BreakCopies(id, 100)
	if problem := c.checkBackup(); !strings.Contains(problem, "web: it ended with status 1") {
		t.Errorf("the request ended with %q", problem)
	}
	if check := c.state().GetCheck(); check.GetNoRoom() || !strings.Contains(check.GetError(), "status 1") {
		t.Errorf("the check is %v", check)
	}
	if text := c.eventText("backup.checked"); !strings.Contains(text, "failed: web: it ended with status 1") {
		t.Errorf("the event is %q", text)
	}
	c.wantClean()
	c.wantFile(filepath.Join(c.data, "note"), "first")
	c.checkRules()
}

// TestCheckWithoutImage has a stack whose app nobody deployed yet, so its copy cannot start.
func TestCheckWithoutImage(t *testing.T) {
	c := newBackupCluster(t)
	c.applyApps("{ target: disk }", "build: {}")
	c.waitLonger("the backup of apps", func() bool { return len(c.stateOf("apps").GetBackups()) == 1 })
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitLonger("the end of the check", func() bool { return c.state().GetCheck() != nil })
}

// TestBackupCheckWaits covers a user who asks for something during a check that nobody asked for.
func TestBackupCheckWaits(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitLonger("the first check", c.checkRuns)
	if problem := c.backup(); problem != "" {
		t.Error(problem)
	}
	if state := c.state(); len(state.GetBackups()) != 2 || state.GetCheck() != nil {
		t.Errorf("the check did not end for the request: %v", state)
	}
	c.waitLonger("the check of the newer backup", func() bool { return c.state().GetCheck() != nil })
	if state := c.state(); state.GetCheck().GetBackupId() != state.GetBackups()[0].GetId() {
		t.Errorf("the check is %v", state.GetCheck())
	}

	c.applyNotes("backup: { target: disk, check: false }\n", "")
	if !c.state().GetSkipsCheck() {
		t.Error("the manifest does not switch the check off")
	}
	c.checkRules()
}
