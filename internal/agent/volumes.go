package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// volumes creates the directories of managed volumes and checks all others.
type volumes struct {
	store      *store.Store
	root       string
	check      func(model.Volume) string
	filesystem func(directory string) (uuid string, err error)
	// inRuntime reports whether the runtime has a volume with this name.
	inRuntime func(ctx context.Context, name string) (bool, error)
}

// place returns the filesystem for new volumes.
func (v *volumes) place() (filesystem string, err error) {
	if v.root == "" {
		return "", errors.New("this agent has no directory for volumes")
	}
	return v.filesystem(v.root)
}

// problem returns why a workload must not start with this volume, or "".
func (v *volumes) problem(volume model.Volume) string {
	if volume.Existing != "" {
		return v.runtimeProblem(volume.Existing)
	}
	if volume.Managed {
		if err := v.prepare(volume); err != nil {
			return err.Error()
		}
	}
	return v.check(volume)
}

func (v *volumes) runtimeProblem(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	found, err := v.inRuntime(ctx, name)
	switch {
	case err != nil:
		return err.Error()
	case !found:
		return "the runtime has no volume " + name
	}
	return ""
}

// prepare creates the directory only when it never existed. An app must not start with an empty directory after the
// loss of its data.
func (v *volumes) prepare(volume model.Volume) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	known, err := v.store.HasVolume(ctx, volume.Directory)
	if err != nil || known {
		return err
	}
	return v.ensure(ctx, volume)
}

// ensure creates the directory also when it existed before. Only a restore may do this, because it brings the data.
func (v *volumes) ensure(ctx context.Context, volume model.Volume) error {
	_, err := os.Stat(volume.Directory)
	if errors.Is(err, os.ErrNotExist) {
		err = v.create(volume)
	}
	if err != nil {
		return err
	}
	return v.store.SaveVolume(ctx, volume.Directory)
}

func (v *volumes) create(volume model.Volume) error {
	stack := filepath.Dir(volume.Directory)
	if filepath.Dir(stack) != filepath.Clean(v.root) {
		return errors.New("the directory " + volume.Directory + " does not exist, and it is not in " + v.root)
	}
	// A disk that is not mounted leaves an empty directory with another filesystem.
	if problem := v.check(model.Volume{Name: volume.Name, Directory: v.root, FilesystemUUID: volume.FilesystemUUID}); problem != "" {
		return errors.New(problem)
	}
	if err := os.MkdirAll(volume.Directory, 0o755); err != nil {
		return err
	}
	return os.Chmod(volume.Directory, 0o755) // the program in the container can have any user
}
