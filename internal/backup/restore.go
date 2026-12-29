package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot/restore"
	"github.com/kopia/kopia/snapshot/snapshotfs"
	"golang.org/x/sys/unix"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// TargetDirectory is where the helper finds the directory of a restore into a directory.
const TargetDirectory = "/target"

// RestoreJob copies volumes of a backup next to their present content. A SwapJob then puts them in place.
type RestoreJob struct {
	BackupID string `json:"backup_id"`
	// ID names the restore. A second run with the same ID starts again.
	ID      string   `json:"id"`
	Volumes []string `json:"volumes"`
}

// ExtractJob writes a whole backup into an empty directory.
type ExtractJob struct {
	BackupID string `json:"backup_id"`
	// Node, Directory and FilesystemUUID are the new places in the manifest.
	Node           string `json:"node"`
	Directory      string `json:"directory"`
	FilesystemUUID string `json:"filesystem_uuid"`
}

// restore works inside the volumes, because the runtime often may not write next to them.
func (h *Helper) restore(ctx context.Context, repository model.BackupRepository, job RestoreJob) (err error) {
	// An earlier restore that failed can have left a copy.
	if err := h.remove(job.Volumes, newPrefix); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, h.remove(job.Volumes, newPrefix))
		}
	}()
	return h.use(ctx, repository, false, func(ctx context.Context, opened repo.DirectRepository) error {
		saved, err := root(ctx, opened, partVolumes, job.BackupID)
		if err != nil {
			return err
		}
		for _, name := range job.Volumes {
			entry, err := saved.Child(ctx, name)
			if err != nil {
				return fmt.Errorf("the volume %s is not in this backup: %w", name, err)
			}
			if err := enoughSpace(ctx, h.volume(name), entry); err != nil {
				return fmt.Errorf("the volume %s: %w", name, err)
			}
			if err := extract(ctx, opened, entry, filepath.Join(h.volume(name), newPrefix+job.ID), false); err != nil {
				return err
			}
			if err := syncFilesystem(h.volume(name)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Helper) extract(ctx context.Context, repository model.BackupRepository, job ExtractJob) error {
	target := filepath.Join(h.Root, TargetDirectory)
	present, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(present, func(entry os.DirEntry) bool { return entry.Name() != lostAndFound }) {
		return errors.New("the directory is not empty")
	}
	return h.use(ctx, repository, false, func(ctx context.Context, opened repo.DirectRepository) error {
		volumes, err := root(ctx, opened, partVolumes, job.BackupID)
		if err != nil {
			return err
		}
		stack, err := root(ctx, opened, partStack, job.BackupID)
		if err != nil {
			return err
		}
		if err := enoughSpace(ctx, target, volumes, stack); err != nil {
			return err
		}
		// Kopia writes a file next to each target, and there is no place next to the directory of the user.
		for _, part := range []struct {
			files fs.Directory
			plain bool
		}{{stack, true}, {volumes, false}} {
			if err := fs.IterateEntries(ctx, part.files, func(ctx context.Context, entry fs.Entry) error {
				return extract(ctx, opened, entry, filepath.Join(target, entry.Name()), part.plain)
			}); err != nil {
				return err
			}
		}
		if err := moveManifest(filepath.Join(target, manifestName), job); err != nil {
			return err
		}
		return syncFilesystem(target)
	})
}

// moveManifest changes the node and the directories of the volumes.
func moveManifest(path string, job ExtractJob) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	stacks, err := manifest.Parse(bytes.NewReader(content))
	if err != nil {
		return err
	}
	stack := stacks[0]
	stack.Node = job.Node
	for index := range stack.Volumes {
		volume := &stack.Volumes[index]
		volume.Directory, volume.FilesystemUUID, volume.Existing = filepath.Join(job.Directory, volume.Name), job.FilesystemUUID, ""
	}
	if content, err = manifest.Export(stack); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

// root returns the files of one part of a backup.
func root(ctx context.Context, repository repo.Repository, part, id string) (fs.Directory, error) {
	found, err := records(ctx, repository, part)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(found, func(record *record) bool { return record.Tags[tagID] == id })
	if index < 0 {
		return nil, errors.New("the backup " + id + " does not exist any more")
	}
	entry, err := snapshotfs.SnapshotRoot(repository, found[index])
	if err != nil {
		return nil, err
	}
	directory, ok := entry.(fs.Directory)
	if !ok {
		return nil, errors.New("the backup " + id + " is damaged")
	}
	return directory, nil
}

// extract writes an entry of a backup to the disk. With plain, the files belong to the runtime user.
func extract(ctx context.Context, repository repo.Repository, entry fs.Entry, target string, plain bool) error {
	output := &restore.FilesystemOutput{TargetPath: target, OverwriteDirectories: true, SkipOwners: plain, SkipPermissions: plain}
	if err := output.Init(ctx); err != nil {
		return err
	}
	cancel := make(chan struct{})
	defer context.AfterFunc(ctx, func() { close(cancel) })()
	_, err := restore.Entry(ctx, repository, output, entry, restore.Options{
		Parallel: 2, Cancel: cancel,
		// By default, Kopia writes small placeholders instead of the files.
		RestoreDirEntryAtDepth: math.MaxInt32,
	})
	// A cancelled restore ends without an error.
	return errors.Join(err, ctx.Err())
}

// enoughSpace checks that the content of a backup fits on a filesystem.
func enoughSpace(ctx context.Context, directory string, entries ...fs.Entry) error {
	var needed uint64
	for _, entry := range entries {
		size := entry.Size()
		if summarized, ok := entry.(fs.DirectoryWithSummary); ok {
			summary, err := summarized.Summary(ctx)
			if err != nil {
				return err
			}
			if summary != nil {
				size = summary.TotalFileSize
			}
		}
		needed += uint64(size)
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(directory, &disk); err != nil {
		return err
	}
	if free := disk.Bavail * uint64(disk.Bsize); free < needed {
		return fmt.Errorf("the restore needs %d MiB, and the disk has %d MiB free", needed>>20, free>>20)
	}
	return nil
}

func (h *Helper) clear() error {
	target := filepath.Join(h.Root, TargetDirectory)
	entries, err := os.ReadDir(target)
	for _, entry := range entries {
		err = errors.Join(err, os.RemoveAll(filepath.Join(target, entry.Name())))
	}
	return err
}
