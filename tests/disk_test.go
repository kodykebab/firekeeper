package tests

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// mount attaches a filesystem to a new directory. It needs root on a test host.
func mount(t *testing.T, arguments ...string) string {
	t.Helper()
	if os.Getenv("FIREKEEPER_TEST_MOUNT") == "" {
		t.Skip("FIREKEEPER_TEST_MOUNT is not set")
	}
	point, err := os.MkdirTemp("", "fk-disk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(point) })
	command(t, "mount", append(arguments, point)...)
	t.Cleanup(func() { exec.Command("umount", point).Run() })
	return point
}

func command(t *testing.T, name string, arguments ...string) {
	t.Helper()
	if output, err := exec.Command(name, arguments...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v: %s", name, arguments, err, output)
	}
}

// fill uses all free space below a directory until the result is called.
func fill(t *testing.T, directory string) (free func()) {
	t.Helper()
	path := filepath.Join(directory, "ballast")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for size := 1 << 16; size > 0; size /= 16 {
		for err = nil; err == nil; {
			_, err = file.Write(make([]byte, size))
		}
		if !errors.Is(err, syscall.ENOSPC) {
			t.Fatal(err)
		}
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// TestControllerDiskFull covers acceptance test A12 for the controller.
func TestControllerDiskFull(t *testing.T) {
	disk := mount(t, "-t", "tmpfs", "-o", "size=8m", "tmpfs")
	t.Setenv("TMPDIR", disk)
	c := newCluster(t)
	c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	free := fill(t, disk)
	// SQLite first writes into the space that it already has.
	saved := uint64(0)
	var refused *pb.ApplyRequest
	for refused == nil && saved < 500 {
		request := &pb.ApplyRequest{Change: change(), Manifest: manifestOf("notes", "arch", fmt.Sprint("web:", saved)), Revisions: map[string]uint64{"notes": saved}}
		if _, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(request)); err != nil {
			t.Logf("refused after %d changes: %v", saved, err)
			refused = request
		} else {
			saved++
		}
	}
	if refused == nil {
		t.Fatal("the disk did not fill")
	}
	if _, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(refused)); err == nil {
		t.Error("the repeat succeeded on a full disk")
	}
	free()
	c.stop()
	c.startController()
	if saved > 0 {
		if generation := c.workload("notes").GetGeneration(); generation != saved {
			t.Errorf("generation %d after %d confirmed changes", generation, saved)
		}
	}
	if _, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(refused)); err != nil {
		t.Errorf("the repeat with free space: %v", err)
	}
	c.waitFor("the last change runs", func() bool {
		workload := c.workload("notes")
		return workload.GetSummary() == pb.Summary_SUMMARY_RUNNING && workload.GetGeneration() == saved+1
	})
}

// TestAgentDiskFull covers acceptance test A12 for the agent.
func TestAgentDiskFull(t *testing.T) {
	disk := mount(t, "-t", "tmpfs", "-o", "size=8m", "tmpfs")
	c := newCluster(t)
	directory := filepath.Join(disk, "agent")
	c.enroll("arch", directory)
	containers := fake.New()
	stopAgent := c.startAgent(directory, containers)
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	free := fill(t, disk)
	job := func(id string) pb.JobState {
		response, err := c.admin.jobs().Get(t.Context(), connect.NewRequest(&pb.JobServiceGetRequest{Id: id}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetJob().GetState()
	}
	// runs tells if the only container has the newest generation.
	runs := func() bool {
		workload := c.workload("notes")
		instances := containers.Of(workload.GetId())
		return len(instances) == 1 && instances[0].State == model.ObservedRunning && instances[0].Generation == workload.GetGeneration()
	}
	last := ""
	for version := 1; ; version++ {
		if version == 200 {
			t.Fatal("the disk did not fill")
		}
		applied, err := c.apply(c.admin, manifestOf("notes", "arch", fmt.Sprint("web:", version)))
		if err != nil {
			t.Fatal(err)
		}
		last = applied.GetJobIds()[0]
		deadline := time.Now().Add(4 * time.Second)
		for job(last) != pb.JobState_JOB_STATE_SUCCEEDED && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if job(last) != pb.JobState_JOB_STATE_SUCCEEDED {
			t.Logf("version %d is %s: %v", version, job(last), c.workload("notes"))
			break
		}
		if !runs() {
			t.Fatalf("version %d succeeded and does not run", version)
		}
	}
	if summary := c.workload("notes").GetSummary(); summary == pb.Summary_SUMMARY_RUNNING && !runs() {
		t.Errorf("the summary is %s", summary)
	}
	c.waitFor("the node reports the full disk", func() bool {
		return slices.Contains(c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE).GetReasons(), "STATE_UNWRITABLE")
	})
	free()
	stopAgent()
	c.startAgent(directory, containers)
	c.waitFor("the last version runs", func() bool { return runs() && c.workload("notes").GetSummary() == pb.Summary_SUMMARY_RUNNING })
	if violations := containers.Violations(); len(violations) > 0 {
		t.Error(violations)
	}
}

// TestHostMissingDisk covers acceptance test A09 with a real agent and container.
func TestHostMissingDisk(t *testing.T) {
	image := filepath.Join(t.TempDir(), "image")
	if os.Getenv("FIREKEEPER_TEST_MOUNT") != "" {
		command(t, "truncate", "-s", "16M", image)
		command(t, "mkfs.ext4", "-q", image)
	}
	point := mount(t, "-o", "loop", image)
	command(t, "udevadm", "settle")
	h := newHost(t)
	data := filepath.Join(point, "data")
	uuid, err := volume.Create(data)
	if err != nil {
		t.Fatal(err)
	}
	h.applyWorkloads(fmt.Sprintf("volumes:\n  data: { directory: %s, filesystem: %s }\n", data, uuid),
		shell("web", "echo x >> /data/starts; sleep 1000", ", init: true, mounts: [{ volume: data, path: /data }]"))
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	stop := &pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}}
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(stop)); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
	command(t, "umount", point)
	start := &pb.StartRequest{Change: change(), Targets: []*pb.Target{target(h.only())}}
	if _, err := h.admin.workloads().Start(t.Context(), connect.NewRequest(start)); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the volume blocks the start", func() bool { return h.only().GetStatus().GetReason() == "VOLUME_NOT_READY" })
	time.Sleep(2 * time.Second)
	if state := h.instances()[0].State; state != model.ObservedStopped {
		t.Errorf("the container is %s", state)
	}
	if left, err := os.ReadDir(point); err != nil || len(left) > 0 {
		t.Errorf("something was written below the mount point: %v, %v", left, err)
	}
	command(t, "mount", "-o", "loop", image, point)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
}
