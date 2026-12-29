package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	// checkInterval is a bit less than a week, so a check follows the backup of the same night.
	checkInterval = 7*24*time.Hour - 12*time.Hour
	checkRetry    = 12 * time.Hour
	cleanTimeout  = 10 * time.Minute
	// checkReserveBytes of memory stay free during a check.
	checkReserveBytes = 512 << 20
)

// errNoRoom means that this node cannot try the backup now, which says nothing about the backup.
var errNoRoom = errors.New("not checked")

// checkDue reports whether the newest backup of a stack should be tried now.
func checkDue(stack model.StackBackup, status model.BackupStatus, now time.Time) bool {
	if stack.SkipCheck || len(stack.Volumes) == 0 || len(status.Backups) == 0 {
		return false
	}
	last := status.Check
	if last == nil {
		return true
	}
	interval := checkInterval
	if last.Error != "" {
		interval = checkRetry
	}
	return status.Backups[0].ID != last.BackupID && now.Sub(last.At) >= interval
}

// check restores the newest backup into a directory of its own and starts copies of the containers there. It returns an
// error only when the result was not saved.
func (b *backups) check(ctx context.Context, stack model.StackBackup) error {
	statuses, err := b.store.BackupStatuses(ctx)
	if err != nil {
		return err
	}
	status := statuses[stack.Repository.Path]
	if len(status.Backups) == 0 {
		return nil
	}
	newest := status.Backups[0]
	failed := b.try(ctx, stack, newest)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status.Check = &model.BackupCheck{At: time.Now(), BackupID: newest.ID, NoRoom: errors.Is(failed, errNoRoom)}
	if failed != nil {
		b.log.Error("a backup did not pass its check", "stack", stack.Stack, "backup", newest.ID, "error", failed)
		status.Check.Error = failed.Error()
	}
	return b.store.SaveBackupStatus(ctx, status)
}

// checkQuietly is a check that nobody asked for. A request of a user ends it.
func (b *backups) checkQuietly(ctx context.Context, stack model.StackBackup) error {
	quiet, cancel := context.WithCancel(ctx)
	defer cancel()
	b.mutex.Lock()
	b.endCheck = cancel
	b.mutex.Unlock()
	err := b.check(quiet, stack)
	if ctx.Err() == nil && quiet.Err() != nil {
		b.log.Info("a request comes before the check of a backup", "stack", stack.Stack)
		return nil
	}
	return err
}

func (b *backups) checkDirectory() string { return filepath.Join(b.volumeDirectory, ".check") }

func (b *backups) try(ctx context.Context, stack model.StackBackup, newest model.Backup) (err error) {
	if b.volumeDirectory == "" {
		return fmt.Errorf("%w: this agent has no directory for volumes", errNoRoom)
	}
	intents, err := b.stack(ctx, stack.Stack)
	if err != nil {
		return err
	}
	if err := b.enoughRoom(intents, newest); err != nil {
		return err
	}
	if err := b.cleanCheck(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, b.cleanCheck(context.WithoutCancel(ctx))) }()
	directory := b.checkDirectory()
	if err := os.Mkdir(directory, 0o700); err != nil {
		return err
	}
	job := backup.Job{Repository: stack.Repository, Extract: &backup.ExtractJob{BackupID: newest.ID, Directory: directory}}
	if _, err := b.help(ctx, job, backup.Agent{}, []runtime.HelperDirectory{{Source: directory, Path: backup.TargetDirectory}}); err != nil {
		return err
	}
	for _, intent := range intents {
		for _, volume := range intent.Volumes {
			if slices.Contains(newest.Volumes, volume.Name) {
				continue
			}
			// The backup leaves this volume out, so it would also be empty after the loss of the host.
			empty := filepath.Join(directory, volume.Name)
			if err := errors.Join(os.MkdirAll(empty, 0o755), os.Chmod(empty, 0o777)); err != nil {
				return err
			}
		}
	}
	return b.engine.TryCopies(ctx, stack.Stack, func(volume model.Volume) model.Volume {
		volume.Directory, volume.Existing = filepath.Join(directory, volume.Name), ""
		return volume
	})
}

// enoughRoom keeps a check from taking the memory or the disk of the apps.
func (b *backups) enoughRoom(intents []model.Intent, newest model.Backup) error {
	memory := int64(checkReserveBytes)
	for _, intent := range intents {
		if intent.IsService() {
			memory += intent.Container.MemoryBytes
		}
	}
	if free := availableMemory(); free > 0 && free < memory {
		return fmt.Errorf("%w: it needs %d MiB of memory, and %d MiB are free", errNoRoom, memory>>20, free>>20)
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(b.volumeDirectory, &disk); err != nil {
		return fmt.Errorf("%w: %w", errNoRoom, err)
	}
	if free := disk.Bavail * uint64(disk.Bsize); free < uint64(newest.SizeBytes) {
		return fmt.Errorf("%w: it needs %d MiB on the disk, and %d MiB are free", errNoRoom, newest.SizeBytes>>20, free>>20)
	}
	return nil
}

// availableMemory returns zero when the system does not tell.
func availableMemory() int64 {
	content, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(content)) {
		if fields := strings.Fields(line); len(fields) == 3 && fields[0] == "MemAvailable:" {
			kibibytes, _ := strconv.ParseInt(fields[1], 10, 64)
			return kibibytes << 10
		}
	}
	return 0
}

// cleanCheck removes everything of a check, also after a crash. The directory goes last, because it shows that there
// can be more.
func (b *backups) cleanCheck(ctx context.Context) error {
	if _, err := os.Stat(b.checkDirectory()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cleanTimeout)
	defer cancel()
	if err := b.containers.RemoveCopies(ctx); err != nil {
		return err
	}
	// The files belong to the users of the containers.
	_, err := b.help(ctx, backup.Job{Clear: &backup.ClearJob{}}, backup.Agent{}, []runtime.HelperDirectory{{Source: b.checkDirectory(), Path: backup.TargetDirectory}})
	if err != nil {
		return err
	}
	return os.Remove(b.checkDirectory())
}
