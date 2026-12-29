package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// listFilesTimeout covers a slow target in the internet.
	listFilesTimeout     = 2 * time.Minute
	maximumFileListBytes = 8 << 20
)

func (s backupService) ListBackupFiles(ctx context.Context, request *connect.Request[pb.ListBackupFilesRequest]) (*connect.Response[pb.ListBackupFilesResponse], error) {
	wanted := &pb.ReadBackup{Stack: request.Msg.GetStack(), BackupId: request.Msg.GetBackupId(), Path: request.Msg.GetPath(), List: true}
	var node store.Node
	if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		node, err = backupReader(ctx, tx, wanted)
		return err
	}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, listFilesTimeout)
	defer cancel()
	var content []byte
	if err := s.readBackup(ctx, node, wanted, func(data []byte) error {
		if content = append(content, data...); len(content) > maximumFileListBytes {
			return invalid("the list of %q is too long", wanted.GetPath())
		}
		return nil
	}); err != nil {
		return nil, err
	}
	var found model.BackupFiles
	if err := json.Unmarshal(content, &found); err != nil {
		return nil, err
	}
	response := &pb.ListBackupFilesResponse{Truncated: found.Truncated}
	for _, file := range found.Files {
		response.Files = append(response.Files, &pb.BackupFile{
			Name: file.Name, Kind: wire.Enum[pb.BackupFileKind](pb.BackupFileKind_value, "BACKUP_FILE_KIND_", file.Kind), SizeBytes: file.SizeBytes, ModifiedAt: wire.FromTime(file.ModifiedAt),
		})
	}
	return connect.NewResponse(response), nil
}

func (s backupService) DownloadBackupFile(ctx context.Context, request *connect.Request[pb.DownloadBackupFileRequest], stream *connect.ServerStream[pb.DownloadBackupFileResponse]) error {
	wanted := &pb.ReadBackup{Stack: request.Msg.GetStack(), BackupId: request.Msg.GetBackupId(), Path: request.Msg.GetPath()}
	var node store.Node
	if err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) (err error) {
		if node, err = backupReader(ctx, tx, wanted); err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "backup.file_read", Node: node.Name, Stack: wanted.GetStack(), Message: fmt.Sprintf("a download of %q from the backup %s started", wanted.GetPath(), wanted.GetBackupId())})
	}); err != nil {
		return err
	}
	return s.readBackup(ctx, node, wanted, func(data []byte) error { return stream.Send(&pb.DownloadBackupFileResponse{Data: data}) })
}

// backupReader returns the node of the stack, which has the key and may open the target.
func backupReader(ctx context.Context, tx *store.Tx, wanted *pb.ReadBackup) (store.Node, error) {
	stack, err := tx.Stack(wanted.GetStack())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Node{}, err
	}
	if err := callerOf(ctx).require(store.RoleAdmin, stack.NodeID, wanted.GetStack()); err != nil {
		return store.Node{}, err
	}
	_, target, err := findBackup(tx, wanted.GetStack(), wanted.GetBackupId())
	if err != nil {
		return store.Node{}, err
	}
	if stack.Backup == nil || stack.Backup.Target != target {
		return store.Node{}, invalid("the stack %s does not use the target %s any more. Restore the backup into a directory instead", wanted.GetStack(), target)
	}
	return tx.Node(stack.NodeID)
}

func (c *Controller) readBackup(ctx context.Context, node store.Node, wanted *pb.ReadBackup, receive func([]byte) error) error {
	err := c.readStream(ctx, node.ID, &pb.OpenStream{ReadBackup: wanted}, func(part *pb.SendStreamRequest) error {
		if len(part.GetData()) == 0 {
			return nil
		}
		return receive(part.GetData())
	})
	// This is how an older agent answers, because it looks for the log of a workload.
	if err != nil && connect.CodeOf(err) == connect.CodeFailedPrecondition && err.Error() == errNoContainer.Error() {
		return invalid("the agent of %s is too old for this. Run: fk upgrade", node.Name)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeUnavailable, errors.New("the node "+node.Name+" did not read the backup in time"))
	}
	return err
}

var errNoContainer = connect.NewError(connect.CodeFailedPrecondition, errors.New("the workload has no container"))
