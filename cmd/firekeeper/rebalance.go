package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func rebalanceCommand() *cobra.Command {
	var strategy string
	cmd := &cobra.Command{Use: "rebalance", Short: "Preview stack moves and their effect on capacity", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			plan, err := read(command.Context(), c.metrics.PlanRebalance, &pb.PlanRebalanceRequest{Strategy: strategy})
			if err != nil {
				return err
			}
			return show(command, plan, func() { printRebalance(plan) })
		})}
	cmd.Flags().StringVar(&strategy, "strategy", "", "balanced, spread, consolidate or performance (defaults to cluster strategy)")
	return cmd
}

func printRebalance(plan *pb.PlanRebalanceResponse) {
	fmt.Printf("Strategy: %s. No changes yet. Each move interrupts service.\n", plan.Strategy)
	if len(plan.Steps) == 0 {
		fmt.Println("No eligible moves.")
	}
	for i, s := range plan.Steps {
		fmt.Printf("%d. %s from %s to %s. %s.\n", i+1, s.Stack, s.From, s.To, s.Benefit)
		fmt.Printf("   Available MiB: %s %d to %d, %s %d to %d.\n", s.From, s.SourceBeforeBytes>>20, s.SourceAfterBytes>>20, s.To, s.DestinationBeforeBytes>>20, s.DestinationAfterBytes>>20)
		if s.CopyBytes > 0 {
			fmt.Println("   Estimated copy:", amount(float64(s.CopyBytes), "bytes"))
		}
		for _, warning := range s.Warnings {
			fmt.Println("   Warning:", warning)
		}
	}
	for _, skip := range plan.Skipped {
		fmt.Println("Skipped:", skip)
	}
}
