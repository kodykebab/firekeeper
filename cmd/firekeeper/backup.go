package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func backupCommand() *cobra.Command {
	command := &cobra.Command{
		Use: "backup", Short: "Show, make and restore backups. Without a command, it shows every stack with data", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.backups.ListBackups, &pb.ListBackupsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() { printBackups(response.GetStacks()) })
		}),
	}
	command.AddCommand(backupShowCommand(), backupNowCommand(), backupCheckCommand(), backupRestoreCommand(), backupFilesCommand(), backupDownloadCommand(), backupDiscardCommand(), backupTargetCommand())
	return command
}

func printBackups(stacks []*pb.StackBackups) {
	rows := [][]string{{"STACK", "NODE", "TARGET", "LAST BACKUP", "SIZE", "STATE"}}
	for _, stack := range stacks {
		if len(stack.GetVolumes()) == 0 && stack.GetTarget() == "" && len(stack.GetBackups()) == 0 {
			continue
		}
		last, size := "never", "-"
		if len(stack.GetBackups()) > 0 {
			newest := stack.GetBackups()[0]
			last, size = short(time.Since(newest.GetAt().AsTime()))+" ago", amount(float64(newest.GetSizeBytes()), "bytes")
		}
		rows = append(rows, []string{stack.GetStack(), orDash(stack.GetNode()), orDash(stack.GetTarget()), last, size, markBackup(stack)})
	}
	table(rows...)
}

func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

func backupState(stack *pb.StackBackups) string {
	switch {
	case stack.GetRunning() != pb.BackupAction_BACKUP_ACTION_UNSPECIFIED:
		return word(stack.GetRunning(), "BACKUP_ACTION_") + " runs since " + localTime(stack.GetRunningSince())
	case stack.GetNode() == "":
		return "the stack is gone, its backups stay"
	case stack.GetTarget() == "":
		return "NOT PROTECTED, the manifest has no `backup`"
	case stack.GetError() != "":
		return "FAILED " + localTime(stack.GetFailedAt()) + ": " + stack.GetError()
	case checkFailed(stack):
		return "CHECK FAILED " + localTime(stack.GetCheck().GetAt()) + ": " + stack.GetCheck().GetError()
	case len(stack.GetBackups()) == 0:
		return "waits for the first backup"
	case stack.GetReplacedAt() != nil:
		return "ok, and still holds the data that a restore replaced"
	}
	return "ok"
}

func markBackup(stack *pb.StackBackups) string {
	as := good
	switch {
	case stack.GetRunning() != pb.BackupAction_BACKUP_ACTION_UNSPECIFIED:
		as = active
	case stack.GetNode() == "":
		as = quiet
	case stack.GetTarget() == "":
		as = warning
	case stack.GetError() != "", checkFailed(stack):
		as = bad
	case len(stack.GetBackups()) == 0:
		as = quiet
	}
	return mark(as, prose(backupState(stack)))
}

func checkFailed(stack *pb.StackBackups) bool {
	return stack.GetCheck().GetError() != "" && !stack.GetCheck().GetNoRoom() && !stack.GetSkipsCheck()
}

func checkState(stack *pb.StackBackups) string {
	check := stack.GetCheck()
	switch {
	case check == nil && stack.GetSkipsCheck():
		return "off, the manifest has `check: false`"
	case check == nil:
		return "never"
	case check.GetError() != "":
		return localTime(check.GetAt()) + ": " + check.GetError()
	}
	return localTime(check.GetAt()) + ": the apps started from the backup " + check.GetBackupId()
}

func (c *client) stackBackups(ctx context.Context, name string) (*pb.StackBackups, error) {
	response, err := read(ctx, c.backups.ListBackups, &pb.ListBackupsRequest{})
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(response.GetStacks(), func(stack *pb.StackBackups) bool { return stack.GetStack() == name })
	if index < 0 {
		return nil, usageError("the stack %s does not exist and has no backups", name)
	}
	return response.GetStacks()[index], nil
}

func backupShowCommand() *cobra.Command {
	return &cobra.Command{
		Use: "show STACK", Short: "List the backups of a stack", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			stack, err := c.stackBackups(command.Context(), given[0])
			if err != nil {
				return err
			}
			return show(command, stack, func() { printStackBackups(stack) })
		}),
	}
}

func printStackBackups(stack *pb.StackBackups) {
	rows := [][]string{{"State", markBackup(stack)}, {"Target", orDash(stack.GetTarget())}, {"Next", localTime(stack.GetNextAt())}, {"Last check", checkState(stack)}}
	if len(stack.GetExcludedVolumes()) > 0 {
		rows = append(rows, []string{"Not included", strings.Join(stack.GetExcludedVolumes(), ", ")})
	}
	if stack.GetReplacedAt() != nil {
		rows = append(rows, []string{"Replaced data", "since " + localTime(stack.GetReplacedAt()) + ". Delete it with: fk backup discard " + stack.GetStack()})
	}
	if request := stack.GetRequest(); request != nil {
		rows = append(rows, []string{"Last request", requestState(request)})
	}
	facts(rows...)
	fmt.Println()
	rows = [][]string{{"BACKUP", "TIME", "FILES", "SIZE", "VOLUMES", "DUMPS", "TARGET"}}
	for _, backup := range stack.GetBackups() {
		rows = append(rows, []string{
			backup.GetId(), localTime(backup.GetAt()), fmt.Sprint(backup.GetFiles()), amount(float64(backup.GetSizeBytes()), "bytes"),
			orDash(strings.Join(backup.GetVolumes(), ", ")), orDash(strings.Join(backup.GetDumps(), ", ")), backup.GetTarget(),
		})
	}
	table(rows...)
}

func requestState(request *pb.BackupRequest) string {
	text := word(request.GetAction(), "BACKUP_ACTION_") + " on " + request.GetNode()
	switch {
	case request.GetFinishedAt() == nil:
		return text + " is not complete"
	case request.GetError() != "":
		return text + " failed: " + request.GetError()
	}
	return text + " is complete since " + localTime(request.GetFinishedAt())
}

func backupNowCommand() *cobra.Command {
	var waiting waitOptions
	command := &cobra.Command{
		Use: "now STACK", Short: "Back up a stack now", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := change(command.Context(), c, c.backups.StartBackup, &pb.StartBackupRequest{Stack: given[0]})
			if err != nil {
				return err
			}
			return c.finishBackup(command.Context(), given[0], response.GetRequestId(), waiting)
		}),
	}
	waiting.register(command)
	return command
}

func backupCheckCommand() *cobra.Command {
	var waiting waitOptions
	command := &cobra.Command{
		Use: "check STACK", Short: "Start copies of the containers from the newest backup, and delete them again", Args: arguments(1, 1),
		Long: "Check the newest backup of a stack. The node restores it into a directory of its own, and starts copies of the containers there, which reach only each other. " +
			"The check succeeds when all copies are healthy. The node deletes the copies and their data, and the stack does not notice anything.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := change(command.Context(), c, c.backups.CheckBackup, &pb.CheckBackupRequest{Stack: given[0]})
			if err != nil {
				return err
			}
			return c.finishBackup(command.Context(), given[0], response.GetRequestId(), waiting)
		}),
	}
	waiting.register(command)
	return command
}

func backupRestoreCommand() *cobra.Command {
	var node, directory string
	var yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "restore STACK BACKUP", Short: "Put the volumes of a stack back, or write a backup into an empty directory", Args: arguments(2, 2),
		Long: "Put the volumes of a stack back to a backup. BACKUP is an ID of `fk backup show STACK`, or `latest`.\n\n" +
			"The containers of the stack stop for the last step only. The replaced data stays in the volumes until `fk backup discard STACK`.\n\n" +
			"With --node and --directory, the volumes, the dumps and a changed manifest go into an empty directory on that node, and the stack stays as it is. " +
			"Create the directory there with `sudo install -d -o firekeeper -m 700 DIRECTORY`.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if (node == "") != (directory == "") {
				return usageError("--node and --directory belong together")
			}
			ctx := command.Context()
			stack, err := c.stackBackups(ctx, given[0])
			if err != nil {
				return err
			}
			backup, err := findBackup(stack, given[1])
			if err != nil {
				return err
			}
			if node != "" {
				response, err := change(ctx, c, c.backups.ExtractBackup, &pb.ExtractBackupRequest{Stack: given[0], BackupId: backup.GetId(), Node: node, Directory: directory})
				if err != nil {
					return err
				}
				return c.finishBackup(ctx, given[0], response.GetRequestId(), waiting)
			}
			fmt.Printf("The volumes %s of %s go back to %s. Its containers stop for a moment.\nThe present data stays in the volumes until: fk backup discard %s\n",
				strings.Join(backup.GetVolumes(), ", "), given[0], localTime(backup.GetAt()), given[0])
			if err := confirm(ctx, "Restore?", yes); err != nil {
				return err
			}
			response, err := change(ctx, c, c.backups.RestoreBackup, &pb.RestoreBackupRequest{Stack: given[0], BackupId: backup.GetId()})
			if err != nil {
				return err
			}
			return c.finishBackup(ctx, given[0], response.GetRequestId(), waiting)
		}),
	}
	command.Flags().StringVar(&node, "node", "", "node of the empty directory")
	command.Flags().StringVar(&directory, "directory", "", "empty directory on that node")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

func findBackup(stack *pb.StackBackups, id string) (*pb.Backup, error) {
	if len(stack.GetBackups()) == 0 {
		return nil, usageError("the stack %s has no backup", stack.GetStack())
	}
	if id == "latest" {
		return stack.GetBackups()[0], nil
	}
	index := slices.IndexFunc(stack.GetBackups(), func(backup *pb.Backup) bool { return backup.GetId() == id })
	if index < 0 {
		return nil, usageError("the stack %s has no backup %s. Run: fk backup show %s", stack.GetStack(), id, stack.GetStack())
	}
	return stack.GetBackups()[index], nil
}

func backupDiscardCommand() *cobra.Command {
	var yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "discard STACK", Short: "Delete the data that a restore replaced", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if err := confirm(command.Context(), "Delete the data that the last restores of "+given[0]+" replaced?", yes); err != nil {
				return err
			}
			response, err := change(command.Context(), c, c.backups.DiscardReplaced, &pb.DiscardReplacedRequest{Stack: given[0]})
			if err != nil {
				return err
			}
			return c.finishBackup(command.Context(), given[0], response.GetRequestId(), waiting)
		}),
	}
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

// finishBackup waits for a request when the user asked for it.
func (c *client) finishBackup(ctx context.Context, name, id string, waiting waitOptions) error {
	if !waiting.waits() {
		fmt.Printf("Requested. Follow it with: fk backup show %s\n", name)
		return nil
	}
	return follow(ctx, waiting.limit(), "fk backup show "+name, func(ctx context.Context) (progress, error) {
		stack, err := c.stackBackups(ctx, name)
		if err != nil {
			return progress{}, err
		}
		request := stack.GetRequest()
		now := step{name: name, tone: active, text: word(request.GetAction(), "BACKUP_ACTION_") + " on " + request.GetNode()}
		result := progress{late: exitError{exitUnfinished, fmt.Errorf("the request continues. Follow it with: fk backup show %s", name)}}
		switch {
		case request.GetId() != id:
			now.tone, now.text = warning, "Another request followed."
			result.err = exitError{exitUnfinished, errors.New("another request followed. Run: fk backup show " + name)}
		case request.GetError() != "":
			now.tone, now.text = bad, requestState(request)
			result.err = exitError{exitUnfinished, errors.New(requestState(request))}
		case request.GetFinishedAt() != nil:
			now.tone, now.text, now.report, result.done = good, requestState(request), requestState(request), true
		}
		result.steps = []step{now}
		return result, nil
	})
}
