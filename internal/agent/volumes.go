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
	storageClass string
	locations    map[string]model.StorageLocation
	store        *store.Store
	root         string
	check        func(model.Volume) string
	filesystem   func(directory string) (uuid string, err error)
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
	saved, known, err := v.store.Volume(ctx, volume.Directory)
	switch {
	case err != nil:
		return err
	case saved.Ended:
		return errors.New("the agent still deletes the volume of the last preview with this name")
	case volume.Preview:
		return v.preparePreview(ctx, volume, saved.Preview != "", known)
	case known:
		return nil
	}
	return v.ensure(ctx, volume)
}

// preparePreview creates an empty directory for a preview. The agent deletes it later, so it must never take one that
// can hold other data. It saves this before it creates the directory, because it can end in between.
func (v *volumes) preparePreview(ctx context.Context, volume model.Volume, own, known bool) error {
	_, err := os.Lstat(volume.Directory)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case err != nil && !missing:
		return err
	case own && !missing:
		return nil
	case !own && (known || !missing):
		return errors.New("the directory " + volume.Directory + " can hold the data of another stack, so the preview cannot use it. Move it away")
	}
	if err := v.checkPlace(volume); err != nil {
		return err
	}
	if err := v.store.SaveVolume(ctx, volume.Directory, filepath.Base(filepath.Dir(volume.Directory))); err != nil {
		return err
	}
	return v.create(volume)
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
	return v.store.SaveVolume(ctx, volume.Directory, "")
}

func (v *volumes) create(volume model.Volume) error {
	if err := v.checkPlace(volume); err != nil {
		return err
	}
	if err := os.MkdirAll(volume.Directory, 0o755); err != nil {
		return err
	}
	return os.Chmod(volume.Directory, 0o755) // the program in the container can have any user
}

// checkPlace refuses a new directory outside the root of the agent.
func (v *volumes) checkPlace(volume model.Volume) error {
	stack := filepath.Dir(volume.Directory)
	root := filepath.Dir(stack)
	allowed := v.root != "" && root == filepath.Clean(v.root)
	if !volume.Preview {
		for _, loc := range v.locations {
			if root == loc.Directory && volume.FilesystemUUID == loc.Filesystem {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return errors.New("the directory " + volume.Directory + " does not exist, and it is not in " + v.root)
	}
	// A disk that is not mounted leaves an empty directory with another filesystem.
	if problem := v.check(model.Volume{Name: volume.Name, Directory: root, FilesystemUUID: volume.FilesystemUUID}); problem != "" {
		return errors.New(problem)
	}
	return nil
}
