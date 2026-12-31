package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func nodeDrainCommand() *cobra.Command {
	var targets []string
	cmd := &cobra.Command{Use: "drain NODE", Short: "Plan an evacuation before maintenance", Args: arguments(1, 1), RunE: withClient(func(cmd *cobra.Command, c *client, args []string) error {
		r := &pb.PlanDrainRequest{Node: args[0], Destinations: map[string]string{}}
		for _, value := range targets {
			name, node, ok := strings.Cut(value, "=")
			if !ok || name == "" || node == "" || r.Destinations[name] != "" {
				return fmt.Errorf("use --to STACK=NODE once per stack")
			}
			r.Destinations[name] = node
		}
		result, err := read(cmd.Context(), c.metrics.PlanDrain, r)
		if err != nil {
			return err
		}
		return show(cmd, result, func() { printDrain(result) })
	})}
	cmd.Flags().StringArrayVar(&targets, "to", nil, "choose a destination for a stack (STACK=NODE)")
	return cmd
}

func printDrain(result *pb.PlanDrainResponse) {
	if result.Held {
		fmt.Println("Maintenance hold active.")
	}
	printRebalance(result.Plan)
	for _, blocker := range result.Blockers {
		fmt.Println("Blocked:", blocker)
	}
}
