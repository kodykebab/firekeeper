package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// fileListTimeout covers a target in the internet, which the node opens first.
const fileListTimeout = 2 * time.Minute

func backupFilesCommand() *cobra.Command {
	var id string
	command := &cobra.Command{
		Use: "files STACK [PATH]", Short: "List the files in a backup", Args: arguments(1, 2),
		Long: "List the files in a backup. Without PATH, it lists the volumes, the dumps and the manifest. PATH starts with one of them, such as data/photos.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			backup, err := c.backupOf(command.Context(), given[0], id)
			if err != nil {
				return err
			}
			directory := ""
			if len(given) == 2 {
				directory = strings.Trim(given[1], "/")
			}
			ctx, cancel := context.WithTimeout(command.Context(), fileListTimeout)
			defer cancel()
			response, err := c.backups.ListBackupFiles(ctx, connect.NewRequest(&pb.ListBackupFilesRequest{Stack: given[0], BackupId: backup.GetId(), Path: directory}))
			if err != nil {
				return err
			}
			return show(command, response.Msg, func() { printBackupFiles(response.Msg) })
		}),
	}
	command.Flags().StringVar(&id, "backup", "latest", "ID of `fk backup show STACK`")
	return command
}

func printBackupFiles(list *pb.ListBackupFilesResponse) {
	rows := [][]string{{"SIZE", "CHANGED", "NAME"}}
	for _, file := range list.GetFiles() {
		name, size := printable(file.GetName()), "-"
		switch file.GetKind() {
		case pb.BackupFileKind_BACKUP_FILE_KIND_DIRECTORY:
			name += "/"
		case pb.BackupFileKind_BACKUP_FILE_KIND_FILE:
			size = amount(float64(file.GetSizeBytes()), "bytes")
		}
		rows = append(rows, []string{size, localTime(file.GetModifiedAt()), name})
	}
	table(rows...)
	if list.GetTruncated() {
		fmt.Fprintf(os.Stderr, "\nThe directory has more files. These are the first %d.\n", len(list.GetFiles()))
	}
}

// printable keeps the name of a file from an app from controlling the terminal.
func printable(name string) string {
	if quoted := strconv.Quote(name); strings.Contains(quoted, `\`) {
		return quoted
	}
	return name
}

func backupDownloadCommand() *cobra.Command {
	var id, output string
	command := &cobra.Command{
		Use: "download STACK PATH", Short: "Download one file from a backup", Args: arguments(2, 2),
		Long: "Download one file from a backup, such as data/photos/cat.jpg. `fk backup files STACK` shows the paths.\n\n" +
			"The file goes into the current directory and never replaces another one. For all files, use `fk backup restore` with --directory.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			backup, err := c.backupOf(command.Context(), given[0], id)
			if err != nil {
				return err
			}
			wanted := strings.Trim(given[1], "/")
			receive := func(output io.Writer) error {
				stream, err := c.backups.DownloadBackupFile(command.Context(), connect.NewRequest(&pb.DownloadBackupFileRequest{Stack: given[0], BackupId: backup.GetId(), Path: wanted}))
				if err != nil {
					return err
				}
				defer stream.Close()
				for stream.Receive() {
					if _, err := output.Write(stream.Msg().GetData()); err != nil {
						return err
					}
				}
				return stream.Err()
			}
			if output == "-" {
				return receive(os.Stdout)
			}
			if output == "" {
				output = path.Base(wanted)
			}
			if err := saveNew(output, receive); err != nil {
				return err
			}
			fmt.Printf("Saved %s from the backup of %s.\n", output, localTime(backup.GetAt()))
			return nil
		}),
	}
	command.Flags().StringVar(&id, "backup", "latest", "ID of `fk backup show STACK`")
	command.Flags().StringVarP(&output, "output", "o", "", "file to write, or - for the standard output")
	return command
}

func (c *client) backupOf(ctx context.Context, stack, id string) (*pb.Backup, error) {
	state, err := c.stackBackups(ctx, stack)
	if err != nil {
		return nil, err
	}
	return findBackup(state, id)
}

// saveNew writes a file that does not exist yet, and removes it again when the content is not complete.
func saveNew(name string, write func(io.Writer) error) error {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return usageError("%s already exists. Choose another name with -o", name)
	}
	if err != nil {
		return err
	}
	if err := errors.Join(write(file), file.Close()); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}
