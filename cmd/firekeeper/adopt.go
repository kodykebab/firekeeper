package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func adoptCommand() *cobra.Command {
	var stack string
	var draft, yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "adopt ID...", Short: "Manage discovered containers as they are, without a new container", Args: arguments(1, 64),
		Long: "Manage discovered containers as they are, without a new container.\n\n" +
			"`fk discover` lists the IDs. Firekeeper then starts, stops and restarts these containers, and switches off their restart policy. " +
			"`fk rm` gives them back and leaves them as they are.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.discovery.DraftTakeover, &pb.DraftTakeoverRequest{Ids: given, Stack: stack})
			if err != nil {
				return err
			}
			if draft {
				fmt.Print(response.GetManifest())
				return nil
			}
			return c.apply(command.Context(), response.GetManifest(), false, yes, waiting)
		}),
	}
	command.Flags().StringVar(&stack, "stack", "", "name of a new or an existing stack (default: the compose project or the name of the container)")
	command.Flags().BoolVar(&draft, "manifest", false, "print the manifest for `fk apply` and change nothing")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}
