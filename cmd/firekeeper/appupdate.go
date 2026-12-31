package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func appCheckCommand() *cobra.Command {
	return &cobra.Command{Use: "check STACK [WORKLOAD]", Short: "Check public registry versions without changing workloads", Args: arguments(1, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			ctx := command.Context()
			list, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
			if err != nil {
				return err
			}
			results := &pb.ListUpdatesResponse{}
			for _, i := range list.Images {
				if i.Stack != given[0] || len(given) == 2 && given[1] != i.Workload {
					continue
				}
				response, err := change(ctx, c, c.catalog.CheckImage, &pb.CheckImageRequest{Stack: i.Stack, Workload: i.Workload, Current: i.Current})
				if err != nil {
					return err
				}
				results.Images = append(results.Images, response.Image)
			}
			if len(results.Images) == 0 {
				return fmt.Errorf("no matching registry images")
			}
			return show(command, results, func() { printRegistryImages(results.Images) })
		})}
}

func printRegistryImages(images []*pb.RegistryImage) {
	for _, image := range images {
		fmt.Printf("%s/%s on %s: %s\n", image.Stack, image.Workload, image.Architecture, image.Current)
		switch {
		case image.Problem != "":
			fmt.Println("  Check failed:", image.Problem)
		case image.Candidate != "":
			fmt.Println("  Available:", image.Candidate)
			if image.Major {
				fmt.Println("  Review the major version change.")
			}
			fmt.Println(" ", image.Releases)
		case image.CheckedAt == nil:
			fmt.Println("  Check with fk app check", image.Stack, image.Workload)
		default:
			fmt.Println("  No newer tag in this family.")
		}
	}
}

func appUpdatesCommand() *cobra.Command {
	return &cobra.Command{
		Use: "updates", Short: "List the apps that have a newer version, and the last updates", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				printRegistryImages(response.Images)
				if len(response.GetUpdates()) == 0 {
					fmt.Println("No catalog updates to show.")
					return
				}
				rows := [][]string{{"STACK", "APP", "FROM", "TO", "STATE"}}
				for _, update := range response.GetUpdates() {
					rows = append(rows, []string{update.GetStack(), update.GetApp(), update.GetFrom(), update.GetTo(), mark(updateTones[update.GetState()], word(update.GetState(), "UPDATE_STATE_"))})
				}
				table(rows...)
				for _, update := range response.GetUpdates() {
					if update.ScheduleId != "" {
						fmt.Printf("%s approved for %s to %s\n", update.Stack, update.Starts.AsTime().Format(time.RFC3339), update.Ends.AsTime().Format(time.RFC3339))
					}
					if update.GetError() != "" {
						fmt.Printf("%s: %s\n", update.GetStack(), update.GetError())
					}
				}
			})
		}),
	}
}

func appCancelCommand() *cobra.Command {
	return &cobra.Command{Use: "cancel STACK", Short: "Cancel a scheduled application update", Args: arguments(1, 1), RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
		ctx := command.Context()
		list, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
		if err != nil {
			return err
		}
		for _, u := range list.Updates {
			if u.Stack != given[0] || u.ScheduleId == "" {
				continue
			}
			_, err := change(ctx, c, c.catalog.CancelUpdate, &pb.CancelUpdateRequest{Stack: u.Stack, ScheduleId: u.ScheduleId})
			return err
		}
		return usageError("no scheduled update for %s", given[0])
	})}
}

type updateWindow struct{ at, until string }

func (w *updateWindow) register(command *cobra.Command) {
	command.Flags().StringVar(&w.at, "at", "", "start of the approved window in RFC3339 format")
	command.Flags().StringVar(&w.until, "until", "", "end of the approved window in RFC3339 format")

}

func (w updateWindow) approve(ctx context.Context, yes bool) (*timestamppb.Timestamp, *timestamppb.Timestamp, error) {
	at, until := w.at, w.until
	var starts, ends *timestamppb.Timestamp
	question := "Update now?"
	if at != "" || until != "" {
		begin, err := time.Parse(time.RFC3339, at)
		end, endErr := time.Parse(time.RFC3339, until)
		if err != nil || endErr != nil || !end.After(begin) || !end.After(time.Now()) {
			return nil, nil, usageError("give --at and --until in RFC3339 format with a later end in the future")
		}
		starts, ends = timestamppb.New(begin), timestamppb.New(end)
		question = "Approve updates from " + at + " to " + until + "?"
	}

	return starts, ends, confirm(ctx, question, yes)
}

func appBatchCommand() *cobra.Command {
	var window updateWindow
	var yes bool
	cmd := &cobra.Command{Use: "batch STACK/APP STACK/APP ...", Short: "Review up to 16 updates from different stacks together", Args: arguments(2, 16), RunE: withClient(func(command *cobra.Command, c *client, args []string) error {
		ctx := command.Context()
		list, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
		if err != nil {
			return err
		}
		var selected []*pb.AppUpdate
		seen := map[string]bool{}
		for _, key := range args {
			index := slices.IndexFunc(list.Updates, func(u *pb.AppUpdate) bool {
				return u.Stack+"/"+u.App == key && u.State == pb.UpdateState_UPDATE_STATE_AVAILABLE
			})
			if index < 0 {
				return usageError("check fk app updates for %s", key)
			}
			u := list.Updates[index]
			if seen[u.Stack] || u.Major || u.WithoutBackup || len(u.NewRights) > 0 || u.ReadOnly || len(u.Images) == 0 {
				return usageError("review %s individually. Choose one eligible update per stack", key)
			}
			seen[u.Stack] = true
			selected = append(selected, u)
			fmt.Printf("%s: %s to %s\n", key, u.From, u.To)
			if u.BackupTarget != "" {
				fmt.Println("  Backup:", u.BackupTarget)
			}
			for name, image := range u.Images {
				fmt.Printf("  %s: %s\n", name, image)
			}
		}
		starts, ends, err := window.approve(ctx, yes)
		if err != nil {
			return err
		}
		for i, u := range selected {
			_, err := change(ctx, c, c.catalog.StartUpdate, &pb.StartUpdateRequest{Stack: u.Stack, App: u.App, To: u.To, Images: u.Images, Revision: u.Revision, Starts: starts, Ends: ends})
			if err != nil {
				return fmt.Errorf("%d confirmed. Check %s in fk app updates. Later requests were not sent: %w", i, args[i], err)
			}
			fmt.Println("Accepted", args[i])
		}
		return nil
	})}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	window.register(cmd)
	return cmd
}

func appUpdateCommand() *cobra.Command {
	var window updateWindow
	var withoutBackup, yes, agreed, major bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "update STACK [APP]", Short: "Back up a stack and start the new version of its app", Args: arguments(1, 2),
		Long: "Back up a stack and start the new version of its app.\n\nWhen the new version does not become healthy, the old version and its data come back.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			update, err := c.findUpdate(command.Context(), given)
			if err != nil {
				return err
			}
			fmt.Printf("%s in %s: %s to %s\n", update.GetTitle(), update.GetStack(), update.GetFrom(), update.GetTo())
			for name, image := range update.Images {
				fmt.Printf("  %s: %s\n", name, image)
			}
			if update.GetMajor() {
				fmt.Println("  " + warned("this is a new major version. Read what changed first: "+update.GetHomepage()))
			}
			if update.Major && !major {
				return usageError("read the release notes and pass --accept-major to confirm")
			}
			if update.GetWithoutBackup() && withoutBackup {
				fmt.Println("  " + warned("the stack has no backups, so its data cannot come back after a failed update"))
			}
			if err := agree(command.Context(), update.GetNewRights(), agreed, yes); err != nil {
				return err
			}
			starts, ends, err := window.approve(command.Context(), yes)
			if err != nil {
				return err
			}
			_, err = change(command.Context(), c, c.catalog.StartUpdate, &pb.StartUpdateRequest{
				Starts: starts, Ends: ends, AcceptMajor: major, Images: update.Images, Revision: update.Revision, Stack: update.GetStack(), App: update.GetApp(), To: update.GetTo(), WithoutBackup: withoutBackup, AgreedRights: update.GetNewRights(),
			})
			if err != nil {
				return err
			}
			if starts != nil {
				fmt.Println("Scheduled. Review with fk app updates or cancel with fk app cancel", update.Stack)
				return nil
			}
			if !waiting.waits() {
				fmt.Println("The update runs. Follow it with: fk app updates")
				return nil
			}
			return follow(command.Context(), waiting.limit(), "fk app updates", func(ctx context.Context) (progress, error) { return c.updateProgress(ctx, update.GetStack()) })
		}),
	}
	window.register(command)
	command.Flags().BoolVar(&major, "accept-major", false, "accept a reviewed major version change")
	command.Flags().BoolVar(&withoutBackup, "without-backup", false, "update a stack without backups. Its data cannot come back after a failure")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	command.Flags().BoolVar(&agreed, "agree-rights", false, agreeUsage)
	waiting.register(command)
	return command
}

func (c *client) findUpdate(ctx context.Context, given []string) (*pb.AppUpdate, error) {
	response, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
	if err != nil {
		return nil, err
	}
	var found []*pb.AppUpdate
	for _, update := range response.GetUpdates() {
		open := update.GetState() == pb.UpdateState_UPDATE_STATE_AVAILABLE || update.GetState() == pb.UpdateState_UPDATE_STATE_FAILED && len(update.Images) > 0
		if open && update.GetStack() == given[0] && (len(given) == 1 || update.GetApp() == given[1]) {
			found = append(found, update)
		}
	}
	switch len(found) {
	case 0:
		return nil, usageError("the stack %s has no app with a newer version", given[0])
	case 1:
		return found[0], nil
	}
	return nil, usageError("the stack %s has more than one app with a newer version. Name one of them, as `fk app updates` shows", given[0])
}

func (c *client) updateProgress(ctx context.Context, stack string) (progress, error) {
	response, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
	if err != nil {
		return progress{}, err
	}
	now := step{name: stack, tone: active, text: "Waiting for the update."}
	result := progress{late: exitError{exitUnfinished, errors.New("the update continues. `fk app updates` shows its state")}}
	for _, update := range response.GetUpdates() {
		if update.GetStack() != stack {
			continue
		}
		switch update.GetState() {
		case pb.UpdateState_UPDATE_STATE_BACKING_UP:
			now.text = "Backing up. The old version still runs."
		case pb.UpdateState_UPDATE_STATE_STARTING:
			now.text = "Starting " + update.GetTo() + "."
		case pb.UpdateState_UPDATE_STATE_RETURNING:
			now.text = "The new version does not work, so " + update.GetFrom() + " comes back."
		case pb.UpdateState_UPDATE_STATE_SUCCEEDED:
			now.tone, now.text, now.report, result.done = good, "The new version runs.", "The new version runs.", true
		case pb.UpdateState_UPDATE_STATE_FAILED:
			now.tone, now.text = bad, "The update failed. "+sentence("", update.GetError())
			result.err = exitError{exitUnfinished, fmt.Errorf("the update failed: %s", update.GetError())}
		}
	}
	result.steps = []step{now}
	return result, nil
}
