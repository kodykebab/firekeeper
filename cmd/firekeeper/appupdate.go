package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func appUpdatesCommand() *cobra.Command {
	return &cobra.Command{
		Use: "updates", Short: "List the apps that have a newer version, and the last updates", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if len(response.GetUpdates()) == 0 {
					fmt.Println("Every app has the version of the catalog. A new version of Firekeeper brings new versions of the apps.")
					return
				}
				rows := [][]string{{"STACK", "APP", "FROM", "TO", "STATE"}}
				for _, update := range response.GetUpdates() {
					rows = append(rows, []string{update.GetStack(), update.GetApp(), update.GetFrom(), update.GetTo(), word(update.GetState(), "UPDATE_STATE_")})
				}
				table(rows...)
				for _, update := range response.GetUpdates() {
					if update.GetError() != "" {
						fmt.Printf("%s: %s\n", update.GetStack(), update.GetError())
					}
				}
			})
		}),
	}
}

func appUpdateCommand() *cobra.Command {
	var withoutBackup, yes, agreed bool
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
			if update.GetMajor() {
				fmt.Printf("  warning: this is a new major version. Read what changed first: %s\n", update.GetHomepage())
			}
			if update.GetWithoutBackup() && withoutBackup {
				fmt.Println("  warning: the stack has no backups, so its data cannot come back after a failed update")
			}
			if err := agree(command.Context(), update.GetNewRights(), agreed, yes); err != nil {
				return err
			}
			if err := confirm(command.Context(), "Update now?", yes); err != nil {
				return err
			}
			_, err = change(command.Context(), c, c.catalog.StartUpdate, &pb.StartUpdateRequest{
				Stack: update.GetStack(), App: update.GetApp(), To: update.GetTo(), WithoutBackup: withoutBackup, AgreedRights: update.GetNewRights(),
			})
			if err != nil {
				return err
			}
			if !waiting.wait {
				fmt.Println("The update runs. Follow it with: fk app updates")
				return nil
			}
			return c.waitForUpdate(command.Context(), update.GetStack(), time.Now().Add(waiting.timeout))
		}),
	}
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
		open := update.GetState() != pb.UpdateState_UPDATE_STATE_SUCCEEDED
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

func (c *client) waitForUpdate(ctx context.Context, stack string, deadline time.Time) error {
	for {
		response, err := read(ctx, c.catalog.ListUpdates, &pb.ListUpdatesRequest{})
		if err != nil {
			return err
		}
		for _, update := range response.GetUpdates() {
			switch {
			case update.GetStack() != stack:
			case update.GetState() == pb.UpdateState_UPDATE_STATE_SUCCEEDED:
				fmt.Println("The new version runs.")
				return nil
			case update.GetState() == pb.UpdateState_UPDATE_STATE_FAILED:
				return exitError{exitUnfinished, fmt.Errorf("the update failed: %s", update.GetError())}
			}
		}
		if time.Now().After(deadline) {
			return exitError{exitUnfinished, fmt.Errorf("the update continues. `fk app updates` shows its state")}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
