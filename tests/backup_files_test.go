package tests

import (
	"bytes"
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (c *backupCluster) listFiles(from device, stack, id, path string) (string, error) {
	response, err := from.backups().ListBackupFiles(c.Context(), connect.NewRequest(&pb.ListBackupFilesRequest{Stack: stack, BackupId: id, Path: path}))
	if err != nil {
		return "", err
	}
	var names []string
	for _, file := range response.Msg.GetFiles() {
		names = append(names, file.GetName()+" "+strings.TrimPrefix(file.GetKind().String(), "BACKUP_FILE_KIND_"))
	}
	return strings.Join(names, ", "), nil
}

func (c *backupCluster) download(ctx context.Context, from device, stack, id, path string) ([]byte, error) {
	stream, err := from.backups().DownloadBackupFile(ctx, connect.NewRequest(&pb.DownloadBackupFileRequest{Stack: stack, BackupId: id, Path: path}))
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var content bytes.Buffer
	for stream.Receive() {
		content.Write(stream.Msg().GetData())
	}
	return content.Bytes(), stream.Err()
}

func TestFilesOfABackup(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	big := make([]byte, 2<<20)
	random := rand.NewChaCha8([32]byte{1})
	random.Read(big)
	if err := os.WriteFile(filepath.Join(c.data, "big"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	c.applyNotes("backup: { target: disk }\n", "")
	id := c.waitForBackups(1).GetBackups()[0].GetId()
	c.write("second")

	if found, err := c.listFiles(c.admin, "notes", id, ""); err != nil || found != "data DIRECTORY, dump_files DIRECTORY, manifest.yaml FILE" {
		t.Errorf("the top of the backup: %s, %v", found, err)
	}
	if found, err := c.listFiles(c.admin, "notes", id, "data"); err != nil || found != "big FILE, note FILE" {
		t.Errorf("the volume: %s, %v", found, err)
	}
	if content, err := c.download(t.Context(), c.admin, "notes", id, "data/note"); err != nil || string(content) != "first" {
		t.Errorf("the note: %q, %v", content, err)
	}
	if text := c.eventText("backup.file_read"); !strings.Contains(text, `"data/note"`) {
		t.Errorf("the activity log says %q", text)
	}
	if content, err := c.download(t.Context(), c.admin, "notes", id, "data/big"); err != nil || !bytes.Equal(content, big) {
		t.Errorf("the big file: %d bytes, %v", len(content), err)
	}

	operator := c.deviceWith(pb.Role_ROLE_OPERATOR)
	_, err := c.listFiles(operator, "notes", id, "")
	wantCode(t, "a list for an operator", err, connect.CodePermissionDenied)
	_, err = c.download(t.Context(), operator, "notes", id, "data/note")
	wantCode(t, "a download for an operator", err, connect.CodePermissionDenied)
	_, err = c.download(t.Context(), c.admin, "notes", id, "data/none")
	wantCode(t, "a missing file", err, connect.CodeFailedPrecondition)
	_, err = c.listFiles(c.admin, "notes", "20260101-000000-none", "")
	wantCode(t, "a missing backup", err, connect.CodeNotFound)

	// The reader leaves in the middle. The next one gets the place.
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := c.admin.backups().DownloadBackupFile(ctx, connect.NewRequest(&pb.DownloadBackupFileRequest{Stack: "notes", BackupId: id, Path: "data/big"}))
	if err != nil || !stream.Receive() {
		t.Fatalf("the start of a download: %v, %v", err, stream.Err())
	}
	cancel()
	stream.Close()
	if content, err := c.download(t.Context(), c.admin, "notes", id, "data/note"); err != nil || string(content) != "first" {
		t.Errorf("after a reader left: %q, %v", content, err)
	}

	// A slow reader does not stop a backup.
	stream, err = c.admin.backups().DownloadBackupFile(t.Context(), connect.NewRequest(&pb.DownloadBackupFileRequest{Stack: "notes", BackupId: id, Path: "data/big"}))
	if err != nil || !stream.Receive() {
		t.Fatalf("the start of a slow download: %v, %v", err, stream.Err())
	}
	if problem := c.backup(); problem != "" {
		t.Error(problem)
	}
	stream.Close()
	c.waitForBackups(2)

	c.arch.containers.SetPlan(func(call string) fake.Outcome { return fake.Outcome{Refuse: call == "helper"} })
	_, err = c.download(t.Context(), c.admin, "notes", id, "data/note")
	wantCode(t, "a runtime that starts no helper", err, connect.CodeFailedPrecondition)
	c.arch.containers.SetPlan(func(string) fake.Outcome { return fake.Outcome{} })

	c.arch.stop()
	c.waitFor("arch is away", func() bool {
		_, err := c.listFiles(c.admin, "notes", id, "")
		return connect.CodeOf(err) == connect.CodeUnavailable
	})
	c.start(c.arch)
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.applyNotes("", "")
	_, err = c.listFiles(c.admin, "notes", id, "")
	wantCode(t, "a stack without backups", err, connect.CodeInvalidArgument)
	c.checkRules()
}
