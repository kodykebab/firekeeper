package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func moveCommand() *cobra.Command {
	var node string
	var yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "move STACK", Short: "Move a stack and its data to another node", Args: arguments(1, 1),
		Long: "Move a stack and its data to another node.\n\nThe apps stop while the data moves. They return to their old node when the move fails. The old data stays there.\n\nWithout --to, the command shows the last move.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if node == "" {
				return c.showMove(command, given[0])
			}
			plan, err := read(command.Context(), c.stacks.PlanMove, &pb.PlanMoveRequest{Stack: given[0], Node: node})
			if err != nil {
				return err
			}
			fmt.Printf("%s: %s to %s\n", given[0], plan.GetFrom(), node)
			for _, volume := range plan.GetVolumes() {
				fmt.Printf("  volume %s: %s\n", volume.GetName(), volume.GetDirectory())
			}
			for _, warning := range plan.GetWarnings() {
				fmt.Printf("  warning: %s\n", warning)
			}
			if err := confirm(command.Context(), "The apps stop while their data moves. Move now?", yes); err != nil {
				return err
			}
			if _, err := change(command.Context(), c, c.stacks.StartMove, &pb.StartMoveRequest{Stack: given[0], Node: node, Revision: plan.GetRevision()}); err != nil {
				return err
			}
			if !waiting.wait {
				fmt.Printf("The move runs. Follow it with: fk move %s\n", given[0])
				return nil
			}
			return c.waitForMove(command.Context(), given[0], time.Now().Add(waiting.timeout))
		}),
	}
	command.Flags().StringVar(&node, "to", "", "name of the new node")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

func (c *client) showMove(command *cobra.Command, stack string) error {
	response, err := read(command.Context(), c.stacks.Get, &pb.StackServiceGetRequest{Name: stack})
	if err != nil {
		return err
	}
	move := response.GetStack().GetMove()
	if move == nil {
		return usageError("the stack %s runs on %s and never moved. Name a new node with --to", stack, response.GetStack().GetNode())
	}
	return show(command, move, func() { fmt.Println(moveText(move)) })
}

func (c *client) waitForMove(ctx context.Context, stack string, deadline time.Time) error {
	state := pb.MoveState_MOVE_STATE_UNSPECIFIED
	for {
		response, err := read(ctx, c.stacks.Get, &pb.StackServiceGetRequest{Name: stack})
		if err != nil {
			return err
		}
		move := response.GetStack().GetMove()
		if move.GetState() != state {
			state = move.GetState()
			fmt.Println(moveText(move))
		}
		switch {
		case state == pb.MoveState_MOVE_STATE_SUCCEEDED:
			return nil
		case state == pb.MoveState_MOVE_STATE_FAILED:
			return exitError{exitUnfinished, errors.New("the stack did not move")}
		case time.Now().After(deadline):
			return exitError{exitUnfinished, fmt.Errorf("the move continues. `fk move %s` shows its state", stack)}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func moveText(move *pb.Move) string {
	switch move.GetState() {
	case pb.MoveState_MOVE_STATE_BACKING_UP:
		return "Backing up. The apps still run on " + move.GetFrom() + "."
	case pb.MoveState_MOVE_STATE_STOPPING:
		return "Stopping the apps on " + move.GetFrom() + "."
	case pb.MoveState_MOVE_STATE_COPYING:
		return "Copying the data to " + move.GetTo() + "."
	case pb.MoveState_MOVE_STATE_STARTING:
		return "Starting the apps on " + move.GetTo() + "."
	case pb.MoveState_MOVE_STATE_RETURNING:
		return "The apps do not work on " + move.GetTo() + ", so they return to " + move.GetFrom() + ": " + move.GetError()
	case pb.MoveState_MOVE_STATE_FAILED:
		return "The move to " + move.GetTo() + " failed. " + move.GetError()
	}
	text := "The stack runs on " + move.GetTo() + " now. Write this node into your manifest, or get the new one with fk export."
	if len(move.GetOldDirectories()) > 0 {
		text += "\nThe old data stays on " + move.GetFrom() + ". Delete it when you no longer need it: " + strings.Join(move.GetOldDirectories(), ", ")
	}
	return text
}
