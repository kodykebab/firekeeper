package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/maintenance"
	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/snapshotmaintenance"
	"github.com/kopia/kopia/snapshot/upload"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// The default is scrypt, which needs 64 MiB. The password is a random key, so it adds nothing.
	keyDerivation = "pbkdf2-sha256-600000"
	compression   = "zstd-fastest"

	// The names of volumes and workloads have no comma.
	tagID, tagVolumes, tagDumps = "backup", "volumes", "dumps"
	// partVolumes is written last, so a backup without it is not complete.
	partVolumes = "/volumes"
	partStack   = "/stack"
	// snapshotName is short enough to stay at the top of the directory. Kopia ignores names that it does not know.
	snapshotName = "firekeeper-snapshot"
)

// client is the same on every node, because Kopia lets only the owner clean a repository.
var client = repo.ClientOptions{Hostname: "firekeeper", Username: "firekeeper"}

func source(part string) snapshot.SourceInfo {
	return snapshot.SourceInfo{Host: client.Hostname, UserName: client.Username, Path: part}
}

// use opens the repository, and creates it when create is set and it does not exist.
func (h *Helper) use(ctx context.Context, repository model.BackupRepository, create bool, run func(context.Context, repo.DirectRepository) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	storage, err := blob.NewStorage(ctx, h.connection(repository), create)
	if err != nil {
		return err
	}
	defer storage.Close(ctx)
	// Kopia needs its configuration in a file. In the container, this directory is only in memory.
	directory, err := os.MkdirTemp("", "firekeeper-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	file := filepath.Join(directory, "repository.config")
	connect := func() error {
		return repo.Connect(ctx, file, storage, repository.Password, &repo.ConnectOptions{ClientOptions: client})
	}
	err = connect()
	if errors.Is(err, repo.ErrRepositoryNotInitialized) && create {
		options := &repo.NewRepositoryOptions{FormatBlockKeyDerivationAlgorithm: keyDerivation}
		if err = repo.Initialize(ctx, storage, options, repository.Password); err == nil {
			err = connect()
		}
	}
	if err != nil {
		return err
	}
	opened, err := repo.Open(ctx, file, repository.Password, &repo.Options{
		DisableRepositoryLog: true, OnFatalError: func(err error) { cancel(err) },
	})
	if err != nil {
		return err
	}
	defer opened.Close(ctx)
	direct, ok := opened.(repo.DirectRepository)
	if !ok {
		return errors.New("the repository is not direct")
	}
	if err := run(ctx, direct); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	return nil
}

// record is one part of a backup in the repository.
type record = snapshot.Manifest

func records(ctx context.Context, repository repo.Repository, part string) ([]*record, error) {
	from := source(part)
	ids, err := snapshot.ListSnapshotManifests(ctx, repository, &from, nil)
	if err != nil {
		return nil, err
	}
	list, err := snapshot.LoadSnapshots(ctx, repository, ids)
	slices.SortFunc(list, func(a, b *record) int { return b.StartTime.ToTime().Compare(a.StartTime.ToTime()) })
	return list, err
}

// list returns the complete backups, the newest first.
func list(ctx context.Context, repository repo.Repository) ([]model.Backup, error) {
	volumes, err := records(ctx, repository, partVolumes)
	if err != nil {
		return nil, err
	}
	stacks, err := records(ctx, repository, partStack)
	if err != nil {
		return nil, err
	}
	var backups []model.Backup
	for _, last := range volumes {
		backup := model.Backup{ID: last.Tags[tagID], At: last.StartTime.ToTime(), Volumes: names(last.Tags[tagVolumes]), Dumps: names(last.Tags[tagDumps])}
		index := slices.IndexFunc(stacks, func(stack *record) bool { return stack.Tags[tagID] == backup.ID })
		if index < 0 {
			continue
		}
		for _, part := range []*record{last, stacks[index]} {
			backup.Files += part.RootEntry.DirSummary.TotalFileCount
			backup.SizeBytes += part.RootEntry.DirSummary.TotalFileSize
		}
		backups = append(backups, backup)
	}
	return backups, nil
}

func names(tag string) []string {
	return strings.FieldsFunc(tag, func(r rune) bool { return r == ',' })
}

// clean deletes the backups that are not in keep, and the parts of backups that never ended.
func clean(ctx context.Context, writer repo.RepositoryWriter, keep []string) error {
	for _, part := range []string{partVolumes, partStack} {
		found, err := records(ctx, writer, part)
		if err != nil {
			return err
		}
		for _, old := range found {
			if slices.Contains(keep, old.Tags[tagID]) {
				continue
			}
			if err := writer.DeleteManifest(ctx, old.ID); err != nil && !errors.Is(err, manifest.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// saveSnapshot puts the snapshot of the controller next to the blobs. The recovery key opens it without this repository.
func (h *Helper) saveSnapshot(ctx context.Context, repository repo.DirectRepository) error {
	response, err := h.agent.call(ctx, http.MethodGet, "/snapshot", nil)
	var status StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, maximumBlobBytes+1))
	if err != nil {
		return err
	}
	if len(content) > maximumBlobBytes {
		return fmt.Errorf("it is larger than %d MiB", maximumBlobBytes>>20)
	}
	return repo.DirectWriteSession(ctx, repository, repo.WriteSessionOptions{Purpose: "snapshot"}, func(ctx context.Context, writer repo.DirectRepositoryWriter) error {
		return writer.BlobStorage().PutBlob(ctx, snapshotName, blobBytes(content), blob.PutOptions{})
	})
}

// maintain deletes data that no backup needs. Kopia does this at most once a day and waits until the data is old enough.
func maintain(ctx context.Context, repository repo.DirectRepository) error {
	return repo.DirectWriteSession(ctx, repository, repo.WriteSessionOptions{Purpose: "maintenance"}, func(ctx context.Context, writer repo.DirectRepositoryWriter) error {
		set, err := maintenance.HasParams(ctx, writer)
		if err != nil {
			return err
		}
		if !set {
			parameters := maintenance.DefaultParams()
			parameters.Owner = client.UsernameAtHost()
			if err := maintenance.SetParams(ctx, writer, &parameters); err != nil {
				return err
			}
		}
		return snapshotmaintenance.Run(ctx, writer, maintenance.ModeAuto, false, maintenance.SafetyFull)
	})
}

// files is the policy of each copy. The default of Kopia leaves out directories that look like a cache, and lets a
// file in the volume name more files to leave out.
func files(ignoreErrors bool) *policy.Tree {
	rules := *policy.DefaultPolicy
	rules.CompressionPolicy = policy.CompressionPolicy{CompressorName: compression}
	rules.FilesPolicy = policy.FilesPolicy{IgnoreCacheDirectories: policy.NewOptionalBool(false)}
	rules.ErrorHandlingPolicy = policy.ErrorHandlingPolicy{
		IgnoreFileErrors: policy.NewOptionalBool(policy.OptionalBool(ignoreErrors)), IgnoreDirectoryErrors: policy.NewOptionalBool(policy.OptionalBool(ignoreErrors)),
		IgnoreUnknownTypes: policy.NewOptionalBool(true),
	}
	return policy.BuildTree(nil, &rules)
}

func uploader(writer repo.RepositoryWriter) *upload.Uploader {
	result := upload.NewUploader(writer)
	result.ParallelUploads = 2
	return result
}
