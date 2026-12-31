package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func nodeDrainCommand() *cobra.Command {
	var targets []string
	var apply, yes bool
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
		if !apply {
			return show(cmd, result, func() { printDrain(result) })
		}
		printDrain(result)
		if result.Held || result.NodeId == "" || len(result.Blockers) > 0 {
			return fmt.Errorf("check the maintenance hold and blockers before draining")
		}
		ctx := cmd.Context()
		if err := confirm(ctx, "Interrupt these stacks, move them in order and hold the empty node?", yes); err != nil {
			return err
		}
		if err := c.runMoves(ctx, result.Plan); err != nil {
			return err
		}
		_, err = change(ctx, c, c.nodes.FinishDrain, &pb.FinishDrainRequest{NodeId: result.NodeId, Completed: result.Plan.Steps})
		if err != nil {
			return fmt.Errorf("check fk node maintenance %s before taking any action: %w", args[0], err)
		}
		fmt.Println("No managed workloads remain. Maintenance hold confirmed.")
		return nil
	})}
	cmd.Flags().BoolVar(&apply, "apply", false, "move stacks and hold the empty node")
	cmd.Flags().BoolVar(&yes, "yes", false, "skip confirmation with --apply")
	cmd.Flags().StringArrayVar(&targets, "to", nil, "choose a destination for a stack (STACK=NODE)")
	return cmd
}

func nodeMaintenanceCommand() *cobra.Command {
	return &cobra.Command{Use: "maintenance NODE", Short: "Inspect a hold and remaining evacuation blockers", Args: arguments(1, 1), RunE: withClient(func(cmd *cobra.Command, c *client, args []string) error {
		result, err := read(cmd.Context(), c.metrics.PlanDrain, &pb.PlanDrainRequest{Node: args[0]})
		if err != nil {
			return err
		}
		return show(cmd, result, func() { printDrain(result) })
	})}
}

func nodeResumeCommand() *cobra.Command {
	return &cobra.Command{Use: "resume NODE", Short: "End maintenance and preview redistribution", Args: arguments(1, 1), RunE: withClient(func(cmd *cobra.Command, c *client, args []string) error {
		ctx := cmd.Context()
		if _, err := change(ctx, c, c.nodes.SetHold, &pb.SetHoldRequest{Id: args[0]}); err != nil {
			return err
		}
		plan, err := read(ctx, c.metrics.PlanRebalance, &pb.PlanRebalanceRequest{Strategy: "spread"})
		if err != nil {
			return fmt.Errorf("hold ended. Cannot preview redistribution: %w", err)
		}
		return show(cmd, plan, func() { fmt.Println("Hold ended. Redistribution preview:"); printRebalance(plan) })
	})}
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
