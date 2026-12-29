package agent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestManagedVolume(t *testing.T) {
	directory := t.TempDir()
	database, err := store.Create(filepath.Join(directory, "agent.db"), model.Authority{ID: "a", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	root, mounted := filepath.Join(directory, "volumes"), "disk"
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := &volumes{store: database, root: root, check: func(volume model.Volume) string {
		if _, err := os.Stat(volume.Directory); errors.Is(err, os.ErrNotExist) {
			return "missing"
		}
		if volume.FilesystemUUID != mounted {
			return "another disk"
		}
		return ""
	}}
	data := model.Volume{Name: "data", Directory: filepath.Join(root, "notes", "data"), FilesystemUUID: "disk", Managed: true}

	mounted = "root"
	if problem := owner.problem(data); problem != "another disk" {
		t.Errorf("a disk that is not mounted: %q", problem)
	}
	if left, _ := os.ReadDir(root); len(left) > 0 {
		t.Errorf("something was written below the mount point: %v", left)
	}
	mounted = "disk"
	if problem := owner.problem(data); problem != "" {
		t.Errorf("the first use: %q", problem)
	}
	if err := os.RemoveAll(data.Directory); err != nil {
		t.Fatal(err)
	}
	if problem := owner.problem(data); problem != "missing" {
		t.Errorf("lost data must not look like a new volume: %q", problem)
	}
	if err := owner.ensure(t.Context(), data); err != nil || owner.problem(data) != "" {
		t.Errorf("a restore must bring lost data back: %v, %q", err, owner.problem(data))
	}

	outside := data
	outside.Directory = filepath.Join(directory, "elsewhere", "data")
	if problem := owner.problem(outside); !strings.Contains(problem, "is not in") {
		t.Errorf("a directory of nobody: %q", problem)
	}
	unmanaged := model.Volume{Name: "own", Directory: filepath.Join(root, "own", "data"), FilesystemUUID: "disk"}
	if problem := owner.problem(unmanaged); problem != "missing" {
		t.Errorf("a volume of the user: %q", problem)
	}
}

// TestPreviewVolume makes sure that a preview only gets a directory that nobody else used, because the agent deletes it.
func TestPreviewVolume(t *testing.T) {
	directory := t.TempDir()
	database, err := store.Create(filepath.Join(directory, "agent.db"), model.Authority{ID: "a", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	owner := &volumes{store: database, root: directory, check: func(model.Volume) string { return "" }}
	volume := func(stack string, preview bool) model.Volume {
		return model.Volume{Name: "data", Directory: filepath.Join(directory, stack, "data"), Managed: true, Preview: preview}
	}
	want := func(what string, volume model.Volume, problem string) {
		t.Helper()
		if got := owner.problem(volume); problem == "" && got != "" || !strings.Contains(got, problem) {
			t.Errorf("%s: %q, want %q", what, got, problem)
		}
	}
	remove := func(id, stack string) {
		t.Helper()
		intent := model.Intent{WorkloadID: id, Stack: stack, Name: id, Generation: 1, Desired: model.DesiredRemoved, StopTimeout: 1, Container: &model.Container{Image: "x", MemoryBytes: 1 << 20}}
		encoded, err := model.NewEncodedIntent(intent)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.Accept(t.Context(), model.NodeIntent{Authority: model.Authority{ID: "a", Epoch: 1}, Workloads: []model.EncodedIntent{encoded}}); err != nil {
			t.Fatal(err)
		}
		if err := database.Finish(t.Context(), intent); err != nil {
			t.Fatal(err)
		}
	}
	ended := func(want ...string) {
		t.Helper()
		if directories, err := database.EndedVolumes(t.Context()); err != nil || !slices.Equal(directories, want) {
			t.Errorf("the agent deletes %v, want %v, %v", directories, want, err)
		}
	}

	want("a stack", volume("used", false), "")
	want("a preview with the name of an earlier stack", volume("used", true), "data of another stack")
	if err := os.MkdirAll(volume("found", true).Directory, 0o755); err != nil {
		t.Fatal(err)
	}
	want("a preview with a directory of somebody", volume("found", true), "data of another stack")
	outside := volume("x", true)
	outside.Directory = filepath.Join(directory, "a", "b", "data")
	want("a preview in another place", outside, "is not in")

	preview := volume("pr", true)
	want("a preview", preview, "")
	want("its next start", preview, "")
	// The agent ended before it created the directory.
	if err := os.Remove(preview.Directory); err != nil {
		t.Fatal(err)
	}
	want("a start after a crash", preview, "")

	remove("1", "used")
	ended()
	remove("2", "pr")
	ended(preview.Directory)
	want("the next preview", preview, "still deletes")
	want("a stack with the same name", volume("pr", false), "still deletes")
	backups := &backups{store: database, volumeDirectory: filepath.Join(directory, "elsewhere")}
	if err := backups.deleteVolumes(t.Context()); err == nil || !strings.Contains(err.Error(), "not in the directory") {
		t.Errorf("a directory in another place: %v", err)
	}
	if _, err := os.Stat(preview.Directory); err != nil {
		t.Error(err)
	}
	if err := database.ForgetVolume(t.Context(), preview.Directory); err != nil {
		t.Fatal(err)
	}
	ended()
}
