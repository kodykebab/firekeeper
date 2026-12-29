package backup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/repo"

	"github.com/kodykebab/firekeeper/internal/model"
)

// maximumListed keeps the list of a directory below the limits of the messages.
const maximumListed = 5_000

// ReadJob sends one file of a backup to the agent, or the list of a directory.
type ReadJob struct {
	BackupID string `json:"backup_id"`
	// Path is below the volumes, the dumps and the manifest, which an extract also puts into one directory.
	Path string `json:"path"`
	List bool   `json:"list"`
}

func (h *Helper) read(ctx context.Context, repository model.BackupRepository, job ReadJob) (result Result, err error) {
	err = h.use(ctx, repository, false, func(ctx context.Context, opened repo.DirectRepository) error {
		parts := make([]fs.Directory, 2)
		for index, part := range []string{partStack, partVolumes} {
			if parts[index], err = root(ctx, opened, part, job.BackupID); err != nil {
				return err
			}
		}
		if job.Path == "" && job.List {
			result.Listed, err = listed(ctx, parts...)
			return err
		}
		entry, err := find(ctx, parts, job.Path)
		if err != nil {
			return err
		}
		directory, isDirectory := entry.(fs.Directory)
		file, isFile := entry.(fs.File)
		switch {
		case job.List && isDirectory:
			result.Listed, err = listed(ctx, directory)
			return err
		case job.List:
			return fmt.Errorf("%q is no directory", job.Path)
		case !isFile:
			return fmt.Errorf("%q is no file", job.Path)
		}
		content, err := file.Open(ctx)
		if err != nil {
			return err
		}
		defer content.Close()
		return h.agent.tell(ctx, "/file", content)
	})
	return result, err
}

// find never follows a link, so a path cannot leave the backup.
func find(ctx context.Context, parts []fs.Directory, path string) (fs.Entry, error) {
	names := strings.Split(path, "/")
	for _, part := range parts {
		var entry fs.Entry = part
		for index, name := range names {
			directory, ok := entry.(fs.Directory)
			if !ok {
				return nil, fmt.Errorf("%q is no directory", strings.Join(names[:index], "/"))
			}
			var err error
			if entry, err = directory.Child(ctx, name); errors.Is(err, fs.ErrEntryNotFound) {
				entry = nil
				break
			} else if err != nil {
				return nil, err
			}
		}
		if entry != nil {
			return entry, nil
		}
	}
	return nil, fmt.Errorf("the backup has no %q", path)
}

func listed(ctx context.Context, directories ...fs.Directory) (*model.BackupFiles, error) {
	found := &model.BackupFiles{}
	for _, directory := range directories {
		if err := fs.IterateEntries(ctx, directory, func(_ context.Context, entry fs.Entry) error {
			file := model.BackupFile{Name: entry.Name(), Kind: model.BackupFileOther, ModifiedAt: entry.ModTime()}
			switch entry.(type) {
			case fs.Directory:
				file.Kind = model.BackupFileDirectory
			case fs.File:
				file.Kind, file.SizeBytes = model.BackupFileFile, entry.Size()
			}
			found.Files = append(found.Files, file)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(found.Files, func(a, b model.BackupFile) int {
		if (a.Kind == model.BackupFileDirectory) != (b.Kind == model.BackupFileDirectory) {
			if a.Kind == model.BackupFileDirectory {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	if len(found.Files) > maximumListed {
		found.Files, found.Truncated = found.Files[:maximumListed], true
	}
	return found, nil
}
