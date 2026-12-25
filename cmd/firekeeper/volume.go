package main

import (
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func volumeCommand() *cobra.Command {
	command := &cobra.Command{Use: "volume", Short: "Show volumes. Create one on its host with `firekeeper-agent volume create`"}
	command.AddCommand(&cobra.Command{
		Use: "list", Short: "List the volumes of all stacks", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.stacks.List, &pb.StackServiceListRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"VOLUME", "NODE", "DIRECTORY", "FILESYSTEM"}}
				for _, stack := range response.GetStacks() {
					for _, volume := range stack.GetVolumes() {
						rows = append(rows, []string{stack.GetName() + "/" + volume.GetName(), stack.GetNode(), volume.GetDirectory(), volume.GetFilesystemUuid()})
					}
				}
				table(rows...)
			})
		}),
	})
	return command
}
