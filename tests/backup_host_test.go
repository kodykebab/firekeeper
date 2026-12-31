package tests

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// The app writes the same number to two files, one after the other. In a state of one moment, first is at most one
// ahead. Kept is a file that only the app can read.
const countingApp = `trap 'exit 0' TERM; cd /data
[ -e kept ] || { echo original > kept; chmod 600 kept; chown 999:999 kept; }
i=$(cat second 2>/dev/null || echo 0)
while :; do i=$((i+1)); echo $i > new; mv new first; echo $i > new; mv new second; done`

// TestHostBackup backs up and restores with a real agent, a real app and the helper container.
func TestHostBackup(t *testing.T) {
	h := newHost(t)
	volumes, data := h.volume()
	target := h.directoryFor("target")
	uuid, err := volume.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.admin.backups().SetBackupTarget(t.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: "arch", Directory: target, FilesystemUuid: uuid}},
	}})); err != nil {
		t.Fatal(err)
	}
	h.applyWorkloads("backup: { target: disk }\n"+volumes, shell("app", countingApp, ", mounts: [{ volume: data, path: /data }]"))
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	first := h.waitForBackup()

	// An agent that ends at any moment of a backup leaves the app running and the older backup usable.
	for round := range 5 {
		request, err := h.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: h.name}))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(rand.IntN(1500)) * time.Millisecond)
		h.kill()
		h.start()
		if problem := h.requestEnd(request.Msg.GetRequestId()); problem != "" {
			t.Errorf("round %d: %s", round, problem)
		}
		h.appCounts(data)
	}
	for _, backup := range h.backupState().GetBackups() {
		directory := h.directoryFor("extract")
		if _, err := volume.Create(directory); err != nil {
			t.Fatal(err)
		}
		request, err := h.admin.backups().ExtractBackup(t.Context(), connect.NewRequest(&pb.ExtractBackupRequest{
			Change: change(), Stack: h.name, BackupId: backup.GetId(), Node: "arch", Directory: directory,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if problem := h.requestEnd(request.Msg.GetRequestId()); problem != "" {
			t.Fatal(problem)
		}
		one, two := h.number(filepath.Join(directory, "data", "first")), h.number(filepath.Join(directory, "data", "second"))
		if one < two || one > two+1 {
			t.Errorf("the backup %s is not the state of one moment: %d and %d", backup.GetId(), one, two)
		}
	}

	// The same for a restore. The old data exists at each moment.
	for round := range 5 {
		before := h.number(filepath.Join(data, "second"))
		request, err := h.admin.backups().RestoreBackup(t.Context(), connect.NewRequest(&pb.RestoreBackupRequest{Change: change(), Stack: h.name, BackupId: first.GetId()}))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(rand.IntN(2500)) * time.Millisecond)
		h.kill()
		h.start()
		if problem := h.requestEnd(request.Msg.GetRequestId()); problem != "" {
			t.Fatalf("round %d: %s", round, problem)
		}
		h.appCounts(data)
		old, err := filepath.Glob(filepath.Join(data, ".firekeeper-before-*"))
		if err != nil || len(old) != round+1 {
			t.Fatalf("round %d left %v, %v", round, old, err)
		}
		kept := false
		for _, directory := range old {
			kept = kept || h.number(filepath.Join(directory, "second")) >= before
		}
		if !kept {
			t.Errorf("round %d lost the data that it replaced", round)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(data, ".firekeeper-new-*")); len(left) > 0 {
		t.Errorf("copies are left over: %v", left)
	}
}

// TestHostBackupFiles reads files with real helper containers, next to a backup and after the end of an agent.
func TestHostBackupFiles(t *testing.T) {
	h := newHost(t)
	volumes, data := h.volume()
	target := h.directoryFor("target")
	uuid, err := volume.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.admin.backups().SetBackupTarget(t.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: "arch", Directory: target, FilesystemUuid: uuid}},
	}})); err != nil {
		t.Fatal(err)
	}
	write := "set -e; umask 077; head -c 60000000 /dev/urandom > /data/big; sha256sum < /data/big > /data/sum; exec sleep 9999"
	// The cgroup can charge the writer for the entire 60 MB of dirty pages.
	workload := strings.Replace(shell("app", write, ", mounts: [{ volume: data, path: /data }]"), "memory: 32Mi", "memory: 128Mi", 1)
	h.applyWorkloads("backup: { target: disk }\n"+volumes, workload)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	h.waitLonger("the app finishes writing both files", func() bool {
		big, err := os.Stat(filepath.Join(data, "big"))
		sum, readErr := os.ReadFile(filepath.Join(data, "sum"))
		return err == nil && big.Size() == 60000000 && readErr == nil && len(sum) == sha256.Size*2+4
	})
	c := &backupCluster{cluster: h.cluster}
	request, err := h.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: h.name}))
	if err != nil {
		t.Fatal(err)
	}
	if problem := h.requestEnd(request.Msg.GetRequestId()); problem != "" {
		t.Fatal(problem)
	}
	id := h.backupState().GetBackups()[0].GetId()

	started := time.Now()
	if found, err := c.listFiles(h.admin, h.name, id, "data"); err != nil || found != "big FILE, sum FILE" {
		t.Fatalf("the volume: %s, %v", found, err)
	}
	t.Logf("a list took %s", time.Since(started).Round(time.Millisecond))
	if _, err := h.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: h.name})); err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	content, err := c.download(t.Context(), h.admin, h.name, id, "data/big")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d bytes took %s", len(content), time.Since(started).Round(time.Millisecond))
	sum, err := c.download(t.Context(), h.admin, h.name, id, "data/sum")
	if want := fmt.Sprintf("%x  -\n", sha256.Sum256(content)); err != nil || string(sum) != want {
		t.Errorf("the checksum is %q, want %q, %v", sum, want, err)
	}

	stream, err := h.admin.backups().DownloadBackupFile(t.Context(), connect.NewRequest(&pb.DownloadBackupFileRequest{Stack: h.name, BackupId: id, Path: "data/big"}))
	if err != nil || !stream.Receive() {
		t.Fatalf("the start of a download: %v, %v", err, stream.Err())
	}
	h.kill()
	for stream.Receive() {
	}
	if stream.Err() == nil {
		t.Error("the end of the agent looks like the end of the file")
	}
	h.start()
	h.waitFor("the agent reads again", func() bool {
		sum, err = c.download(t.Context(), h.admin, h.name, id, "data/sum")
		return err == nil
	})
	if want := fmt.Sprintf("%x  -\n", sha256.Sum256(content)); string(sum) != want {
		t.Errorf("after a new start, the checksum is %q", sum)
	}
}

func (h *host) directoryFor(name string) string {
	h.Helper()
	directory := filepath.Join(h.TempDir(), name)
	if err := os.Mkdir(directory, 0o777); err != nil {
		h.Fatal(err)
	}
	return directory
}

func (h *host) backupState() *pb.StackBackups {
	h.Helper()
	response, err := h.admin.backups().ListBackups(h.Context(), connect.NewRequest(&pb.ListBackupsRequest{}))
	if err != nil {
		h.Fatal(err)
	}
	return response.Msg.GetStacks()[0]
}

func (h *host) waitForBackup() *pb.Backup {
	h.Helper()
	h.waitLonger("the first backup", func() bool {
		if problem := h.backupState().GetError(); problem != "" {
			h.Fatal(problem)
		}
		return len(h.backupState().GetBackups()) > 0
	})
	return h.backupState().GetBackups()[0]
}

func (h *host) requestEnd(id string) string {
	h.Helper()
	var request *pb.BackupRequest
	h.waitLonger("the end of a request", func() bool {
		request = h.backupState().GetRequest()
		return request.GetId() == id && request.GetFinishedAt() != nil
	})
	return request.GetError()
}

// appCounts checks that the app runs, can read its file and still writes.
func (h *host) appCounts(data string) {
	h.Helper()
	h.waitFor("the app runs", func() bool {
		instances := h.instances()
		return len(instances) == 1 && instances[0].State == model.ObservedRunning
	})
	start := h.number(filepath.Join(data, "second"))
	h.waitFor("the app counts", func() bool { return h.number(filepath.Join(data, "second")) != start })
	if information, err := os.Stat(filepath.Join(data, "kept")); err != nil || information.Mode().Perm() != 0o600 {
		h.Errorf("the file of the app: %v, %v", information, err)
	}
}

func (h *host) number(path string) int {
	h.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		return -1 // a restore moves the files
	}
	number, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		h.Errorf("%s has %q", path, content)
	}
	return number
}
