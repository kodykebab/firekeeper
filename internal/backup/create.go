package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/fs/localfs"
	"github.com/kopia/kopia/fs/virtualfs"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	manifestName = "manifest.yaml"
	// dumpsName is no valid name of a volume, because an extract puts both into one directory.
	dumpsName = "dump_files"
	// ownPrefix starts the names that Firekeeper uses inside a volume.
	ownPrefix = ".firekeeper-"
)

// create makes one backup. The spec describes the steps.
func (h *Helper) create(ctx context.Context, repository model.BackupRepository, job CreateJob) (result Result, err error) {
	err = h.use(ctx, repository, true, func(ctx context.Context, opened repo.DirectRepository) error {
		write := repo.WriteSessionOptions{Purpose: "backup", FlushOnFailure: true}
		if err := repo.WriteSession(ctx, opened, write, func(ctx context.Context, writer repo.RepositoryWriter) error {
			return h.write(ctx, writer, job)
		}); err != nil {
			return err
		}
		if result.Backups, err = list(ctx, opened); err != nil {
			return err
		}
		if err := h.saveSnapshot(ctx, opened); err != nil {
			return fmt.Errorf("the backup is complete, but the snapshot of the controller is not next to it: %w", err)
		}
		if err := maintain(ctx, opened); err != nil {
			return fmt.Errorf("the backup is complete, but its repository was not cleaned: %w", err)
		}
		return nil
	})
	return result, err
}

func (h *Helper) write(ctx context.Context, writer repo.RepositoryWriter, job CreateJob) error {
	stack, err := copyTo(ctx, writer, partStack, h.stackFiles(ctx, job), false)
	if err != nil {
		return err
	}
	stack.Tags = map[string]string{tagID: job.ID, tagVolumes: strings.Join(job.Volumes, ","), tagDumps: strings.Join(job.Dumps, ",")}
	if len(job.Volumes) > 0 {
		// This copy only brings the data to the target. Files can change and disappear meanwhile.
		live, err := h.volumes(job.Volumes)
		if err != nil {
			return err
		}
		if _, err := copyTo(ctx, writer, partVolumes, live, true); err != nil {
			return err
		}
	}
	volumes, err := h.copyFrozen(ctx, writer, job.Volumes)
	if err != nil {
		return err
	}
	volumes.Tags = stack.Tags
	for _, part := range []*record{stack, volumes} {
		if _, err := snapshot.SaveSnapshot(ctx, writer, part); err != nil {
			return err
		}
	}
	found, err := list(ctx, writer)
	if err != nil {
		return err
	}
	return clean(ctx, writer, kept(found, job.Keep))
}

// copyFrozen copies the volumes while the agent keeps the app frozen.
func (h *Helper) copyFrozen(ctx context.Context, writer repo.RepositoryWriter, names []string) (*record, error) {
	previous, err := records(ctx, writer, partVolumes)
	if err != nil {
		return nil, err
	}
	// Only the last frozen copy can tell which files changed. The live copy of this run cannot, because a program can
	// write through memory and the file gets its new time later.
	previous = previous[:min(1, len(previous))]
	if len(names) > 0 {
		if err := h.agent.tell(ctx, "/freeze", nil); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		if err := syncFilesystem(h.volume(name)); err != nil {
			return nil, fmt.Errorf("write the caches of the volume %s: %w", name, err)
		}
	}
	frozen, err := h.volumes(names)
	if err != nil {
		return nil, err
	}
	copied, err := copyTo(ctx, writer, partVolumes, frozen, false, previous...)
	if err != nil || len(names) == 0 {
		return copied, err
	}
	return copied, h.agent.tell(ctx, "/thaw", nil)
}

// copyTo copies a directory into the repository. With live, files that cannot be read are left out.
func copyTo(ctx context.Context, writer repo.RepositoryWriter, part string, directory fs.Directory, live bool, previous ...*record) (*record, error) {
	copied, err := uploader(writer).Upload(ctx, directory, files(live), source(part), previous...)
	switch {
	case err != nil:
		return nil, err
	case live:
		return copied, nil
	case copied.IncompleteReason != "":
		return nil, errors.New("the copy is not complete: " + copied.IncompleteReason)
	case copied.RootEntry.DirSummary.FatalErrorCount > 0:
		failed := copied.RootEntry.DirSummary.FailedEntries[0]
		return nil, fmt.Errorf("%s: %s", failed.EntryPath, failed.Error)
	}
	return copied, nil
}

// stackFiles holds the manifest and the output of the dump commands, which the agent runs.
func (h *Helper) stackFiles(ctx context.Context, job CreateJob) fs.Directory {
	var dumps []fs.Entry
	for _, name := range job.Dumps {
		dumps = append(dumps, virtualfs.StreamingFileFromReader(name, h.dump(ctx, name)))
	}
	return virtualfs.NewStaticDirectory("stack", []fs.Entry{
		virtualfs.NewStaticDirectory(dumpsName, dumps),
		virtualfs.StreamingFileFromReader(manifestName, io.NopCloser(strings.NewReader(job.Manifest))),
	})
}

func (h *Helper) volume(name string) string { return filepath.Join(h.Root, VolumeDirectory, name) }

func (h *Helper) volumes(names []string) (fs.Directory, error) {
	var volumes []fs.Entry
	for _, name := range names {
		// Only in a test, this path is a link.
		path, err := filepath.EvalSymlinks(h.volume(name))
		if err != nil {
			return nil, err
		}
		entry, err := localfs.NewEntry(path)
		if err != nil {
			return nil, err
		}
		directory, ok := entry.(fs.Directory)
		if !ok {
			return nil, errors.New("the volume " + name + " is not a directory")
		}
		volumes = append(volumes, volume{directory, name})
	}
	return virtualfs.NewStaticDirectory("volumes", volumes), nil
}
