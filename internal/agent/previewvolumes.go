package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// deleteVolumes deletes the volumes of the previews that are gone. These are the only volumes that Firekeeper deletes,
// because it created each one empty for the preview.
func (b *backups) deleteVolumes(ctx context.Context) error {
	directories, err := b.store.EndedVolumes(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for _, directory := range directories {
		if err := b.deleteVolume(ctx, directory); err != nil {
			problems = append(problems, fmt.Errorf("cannot delete %s of a closed preview: %w", directory, err))
		}
	}
	return errors.Join(problems...)
}

func (b *backups) deleteVolume(ctx context.Context, directory string) error {
	stack := filepath.Dir(directory)
	if b.volumeDirectory == "" || filepath.Dir(stack) != filepath.Clean(b.volumeDirectory) {
		return errors.New("it is not in the directory for volumes")
	}
	information, err := os.Lstat(directory)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return b.store.ForgetVolume(ctx, directory)
	case err != nil:
		return err
	case !information.IsDir():
		return errors.New("it is not a directory")
	}
	ctx, cancel := context.WithTimeout(ctx, cleanTimeout)
	defer cancel()
	// The files belong to the users of the containers.
	if _, err := b.help(ctx, backup.Job{Clear: &backup.ClearJob{}}, backup.Agent{}, []runtime.HelperDirectory{{Source: directory, Path: backup.TargetDirectory}}); err != nil {
		return err
	}
	if err := os.Remove(directory); err != nil {
		return err
	}
	if err := os.Remove(stack); err != nil && !errors.Is(err, fs.ErrExist) { // it can have other volumes
		return err
	}
	b.log.Info("deleted the volume of a closed preview", "directory", directory)
	return b.store.ForgetVolume(ctx, directory)
}
