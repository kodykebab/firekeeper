package agent

import (
	"errors"
	"os"
	"path/filepath"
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
