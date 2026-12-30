package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func previewsCommand() *cobra.Command {
	return &cobra.Command{
		Use: "previews STACK", Short: "List the copies of a stack for open pull requests", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.stacks.Get, &pb.StackServiceGetRequest{Name: given[0]})
			if err != nil {
				return err
			}
			stack := response.GetStack()
			return show(command, response, func() {
				if stack.GetMaximumPreviews() == 0 {
					fmt.Println("The stack makes no previews. Add `previews: 3` to its manifest.")
				}
				if stack.GetPreviewsProblem() != "" {
					fmt.Println(warned("Firekeeper cannot see the pull requests: " + stack.GetPreviewsProblem()))
				}
				if len(stack.GetPreviews()) == 0 {
					return
				}
				rows := [][]string{{"PULL REQUEST", "STACK", "STATE", "ADDRESS", "TITLE"}}
				for _, preview := range stack.GetPreviews() {
					state := mark(good, "open")
					if preview.GetClosed() {
						state = mark(quiet, "stopped")
					}
					if preview.GetProblem() != "" {
						state = mark(bad, preview.GetProblem())
					}
					rows = append(rows, []string{fmt.Sprintf("#%d", preview.GetPullRequest()), preview.GetStack(), state, orDash(preview.GetUrl()), preview.GetTitle()})
				}
				table(rows...)
			})
		}),
	}
}
