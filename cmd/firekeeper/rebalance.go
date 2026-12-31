package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func rebalanceCommand() *cobra.Command {
	var strategy string
	var apply, yes bool
	cmd := &cobra.Command{Use: "rebalance", Short: "Preview stack moves and their effect on capacity", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			plan, err := read(command.Context(), c.metrics.PlanRebalance, &pb.PlanRebalanceRequest{Strategy: strategy})
			if err != nil {
				return err
			}
			if !apply || len(plan.Steps) == 0 {
				return show(command, plan, func() { printRebalance(plan) })
			}
			printRebalance(plan)
			ctx := command.Context()
			if err := confirm(ctx, "Start the reviewed moves in order?", yes); err != nil {
				return err
			}
			return c.runMoves(ctx, plan)
		})}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the moves with --apply")
	cmd.Flags().BoolVar(&apply, "apply", false, "ask before executing the preview in order")
	cmd.Flags().StringVar(&strategy, "strategy", "", "balanced, spread, consolidate or performance (defaults to cluster strategy)")
	return cmd
}

func (c *client) runMoves(ctx context.Context, plan *pb.PlanRebalanceResponse) error {
	for i, step := range plan.Steps {
		fmt.Printf("Completed %d of %d. Starting %s.\n", i, len(plan.Steps), step.Stack)
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := change(ctx, c, c.metrics.StartRebalanceStep, &pb.StartRebalanceStepRequest{Strategy: plan.Strategy, Step: step, Completed: plan.Steps[:i]})
		if err != nil {
			return fmt.Errorf("stopped at %s, %d later moves not started. Check fk move %s before planning again: %w", step.Stack, len(plan.Steps)-i-1, step.Stack, err)
		}
		if err := follow(ctx, patience, "fk move "+step.Stack, func(ctx context.Context) (progress, error) { return c.moveProgress(ctx, step.Stack, step) }); err != nil {
			return fmt.Errorf("stopped at %s, %d later moves not started. Check fk move %s: %w", step.Stack, len(plan.Steps)-i-1, step.Stack, err)
		}
	}
	return nil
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
