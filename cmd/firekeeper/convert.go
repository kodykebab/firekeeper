package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func convertCommand() *cobra.Command {
	var target, file string
	var draft, undo, yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "convert STACK", Short: "Put normal containers in the place of the existing ones that a stack took over", Args: arguments(1, 1),
		Long: "Put normal containers in the place of the existing ones that a stack took over.\n\n" +
			"Firekeeper reads the settings of the old containers, makes a backup, stops them, and starts new ones with the same image and the same data. " +
			"The old ones start again when the new ones do not work. Firekeeper never deletes them, so --undo can bring them back.\n\n" +
			"After the change, the command shows its result.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.stacks.Get, &pb.StackServiceGetRequest{Name: given[0]})
			if err != nil {
				return err
			}
			stack := response.GetStack()
			if undo {
				return c.undoConversion(command.Context(), stack, yes, waiting)
			}
			if conversion := stack.GetConversion(); conversion != nil && (isOpen(conversion) || !slices.ContainsFunc(stack.GetWorkloads(), (*pb.Workload).GetExisting)) {
				return show(command, conversion, func() { fmt.Println(conversionText(conversion)) })
			}
			request := &pb.PlanConversionRequest{Stack: given[0], BackupTarget: target}
			if file != "" {
				content, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				request.Manifest = string(content)
			}
			plan, err := read(command.Context(), c.stacks.PlanConversion, request)
			if err != nil {
				return err
			}
			if problems := plan.GetProblems(); len(problems) > 0 {
				return exitError{exitUsage, fmt.Errorf("the stack %s cannot change:\n  %s", given[0], strings.Join(problems, "\n  "))}
			}
			if draft {
				printPlannedConversion(os.Stderr, plan)
				fmt.Print(plan.GetManifest())
				return nil
			}
			fmt.Println(plan.GetManifest())
			printPlannedConversion(os.Stdout, plan)
			if err := confirm(command.Context(), "The containers stop for a short time. Convert now?", yes); err != nil {
				return err
			}
			start := &pb.StartConversionRequest{Stack: given[0], Manifest: plan.GetManifest(), Revision: plan.GetRevision()}
			if _, err := change(command.Context(), c, c.stacks.StartConversion, start); err != nil {
				return err
			}
			return c.followConversion(command.Context(), given[0], pb.ConversionState_CONVERSION_STATE_SUCCEEDED, waiting)
		}),
	}
	command.Flags().StringVar(&target, "backup", "", "name of the backup target (default: the only one)")
	command.Flags().BoolVar(&draft, "manifest", false, "print the new manifest and change nothing")
	command.Flags().StringVarP(&file, "file", "f", "", "use this changed manifest")
	command.Flags().BoolVar(&undo, "undo", false, "start the old containers again, with the present data")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	command.MarkFlagsMutuallyExclusive("undo", "manifest")
	command.MarkFlagsMutuallyExclusive("undo", "file")
	waiting.register(command)
	return command
}

func printPlannedConversion(output *os.File, plan *pb.PlanConversionResponse) {
	for _, note := range plan.GetNotes() {
		fmt.Fprintf(output, "  %s\n", note)
	}
	for _, warning := range plan.GetWarnings() {
		fmt.Fprintf(output, "  warning: %s\n", warning)
	}
	if names := plan.GetNewSecrets(); len(names) > 0 {
		fmt.Fprintf(output, "  new secrets: %s\n", strings.Join(names, ", "))
	}
	if len(plan.GetBackedUp()) == 0 {
		fmt.Fprintln(output, "  there is no backup before the change")
	}
}

func isOpen(conversion *pb.Conversion) bool {
	switch conversion.GetState() {
	case pb.ConversionState_CONVERSION_STATE_SUCCEEDED, pb.ConversionState_CONVERSION_STATE_FAILED, pb.ConversionState_CONVERSION_STATE_UNDONE:
		return false
	}
	return true
}

func (c *client) undoConversion(ctx context.Context, stack *pb.Stack, yes bool, waiting waitOptions) error {
	if err := confirm(ctx, "The old containers start again with the present data. Changes of the manifest since then are lost. Continue?", yes); err != nil {
		return err
	}
	if _, err := change(ctx, c, c.stacks.UndoConversion, &pb.UndoConversionRequest{Stack: stack.GetName(), Revision: stack.GetRevision()}); err != nil {
		return err
	}
	return c.followConversion(ctx, stack.GetName(), pb.ConversionState_CONVERSION_STATE_UNDONE, waiting)
}

func (c *client) followConversion(ctx context.Context, stack string, wanted pb.ConversionState, waiting waitOptions) error {
	if !waiting.wait {
		fmt.Printf("The change runs. Follow it with: fk convert %s\n", stack)
		return nil
	}
	state, deadline := pb.ConversionState_CONVERSION_STATE_UNSPECIFIED, time.Now().Add(waiting.timeout)
	for {
		response, err := read(ctx, c.stacks.Get, &pb.StackServiceGetRequest{Name: stack})
		if err != nil {
			return err
		}
		conversion := response.GetStack().GetConversion()
		if conversion.GetState() != state {
			state = conversion.GetState()
			fmt.Println(conversionText(conversion))
		}
		switch {
		case state == wanted:
			return nil
		case state == pb.ConversionState_CONVERSION_STATE_FAILED:
			return exitError{exitUnfinished, errors.New("the stack has its old containers")}
		case time.Now().After(deadline):
			return exitError{exitUnfinished, fmt.Errorf("the change continues. `fk convert %s` shows its state", stack)}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func conversionText(conversion *pb.Conversion) string {
	switch conversion.GetState() {
	case pb.ConversionState_CONVERSION_STATE_BACKING_UP:
		return "Backing up. The old containers still run."
	case pb.ConversionState_CONVERSION_STATE_STOPPING:
		return "Stopping the old containers."
	case pb.ConversionState_CONVERSION_STATE_STARTING:
		return "Starting the new containers."
	case pb.ConversionState_CONVERSION_STATE_RETURNING:
		return strings.TrimSpace("Removing the new containers. " + conversion.GetError())
	case pb.ConversionState_CONVERSION_STATE_FAILED:
		return "The change failed. " + conversion.GetError()
	case pb.ConversionState_CONVERSION_STATE_UNDONE:
		return "The old containers are back."
	}
	text := "The new containers run. Save the new manifest with fk export."
	if names := conversion.GetOldContainers(); len(names) > 0 {
		text += "\nThe old containers are stopped and still exist: " + strings.Join(names, ", ") + ". Delete them when everything works. Until then, fk convert --undo brings them back."
	}
	return text
}
