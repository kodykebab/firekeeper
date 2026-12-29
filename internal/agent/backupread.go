package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/backup"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const readerWait = 15 * time.Second

// read sends a file of a backup, or the list of a directory as JSON. It runs next to the other work, so a slow reader
// never delays a backup.
func (b *backups) read(ctx context.Context, wanted *pb.ReadBackup, output io.Writer) error {
	plan, err := b.store.BackupPlan(ctx)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(plan.Stacks, func(stack model.StackBackup) bool { return stack.Stack == wanted.GetStack() })
	if index < 0 {
		return errors.New("this node makes no backups of the stack")
	}
	select {
	case b.reading <- struct{}{}:
		defer func() { <-b.reading }()
	case <-time.After(readerWait):
		return errors.New("the node still reads another file from a backup. Try again when that is complete")
	case <-ctx.Done():
		return ctx.Err()
	}
	job := backup.Job{Repository: plan.Stacks[index].Repository, Read: &backup.ReadJob{BackupID: wanted.GetBackupId(), Path: wanted.GetPath(), List: wanted.GetList()}}
	result, err := b.help(ctx, job, backup.Agent{File: output}, nil)
	if err != nil || !wanted.GetList() {
		return err
	}
	return json.NewEncoder(output).Encode(result.Listed)
}
