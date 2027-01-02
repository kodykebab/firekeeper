package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func convertCommand() *cobra.Command {
	var target, file string
	var draft, undo, status, yes bool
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
			if status {
				if stack.GetConversion() == nil {
					return show(command, stack, func() { fmt.Println("No conversion recorded.") })
				}
				return show(command, stack, func() {
					fmt.Println(conversionText(stack.GetConversion()))
					for _, workload := range stack.GetWorkloads() {
						state := word(workload.GetSummary(), "SUMMARY_")
						if !workload.GetFresh() {
							state = "unknown"
						}
						fmt.Printf("  %s  %s\n", workload.GetName(), state)
					}
				})
			}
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
			if err := confirm(command.Context(), "Conversion stops the old containers. Undo keeps any data written by the new containers. Convert now?", yes); err != nil {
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
	command.Flags().BoolVar(&status, "status", false, "show the last conversion and current workload states without starting a change")
	command.Flags().BoolVar(&undo, "undo", false, "start the old containers again, with the present data")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	command.MarkFlagsMutuallyExclusive("undo", "manifest", "status")
	command.MarkFlagsMutuallyExclusive("undo", "file", "status")
	command.MarkFlagsMutuallyExclusive("status", "backup")
	waiting.register(command)
	return command
}

func printPlannedConversion(output *os.File, plan *pb.PlanConversionResponse) {
	for _, note := range plan.GetNotes() {
		fmt.Fprintf(output, "  %s\n", note)
	}
	for _, warning := range plan.GetWarnings() {
		fmt.Fprintln(output, "  "+warned(warning))
	}
	if names := plan.GetNewSecrets(); len(names) > 0 {
		fmt.Fprintf(output, "  new secrets: %s\n", strings.Join(names, ", "))
	}
	if plan.StartTimeout != nil {
		fmt.Fprintf(output, "  Startup checks allow %s after the switch. Backup and shutdown take additional time.\n", plan.StartTimeout.AsDuration())
	}
	if names := plan.GetUncheckedWorkloads(); len(names) > 0 {
		fmt.Fprintf(output, "  Check these apps manually after startup. No health check for %s.\n", strings.Join(names, ", "))
	}
	if len(plan.GetBackedUp()) == 0 {
		fmt.Fprintln(output, "  there is no backup before the change")
		return
	}
	fmt.Fprintf(output, "  Back up %s", strings.Join(plan.GetBackedUp(), ", "))
	if plan.BackupTarget != "" {
		fmt.Fprintf(output, " to %s", plan.BackupTarget)
	}
	fmt.Fprintln(output)
	if plan.FreezeLimit != nil {
		fmt.Fprintf(output, "  Writers can pause for up to %s during backup.\n", plan.FreezeLimit.AsDuration())
	}
	if plan.BackupSourceBytes != nil {
		fmt.Fprintf(output, "  Allocated source space is %s. Backup size may differ.\n", amount(float64(plan.GetBackupSourceBytes()), "bytes"))
	} else {
		fmt.Fprintln(output, "  Source size is unknown. Check free space on the backup target before continuing.")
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
	if !waiting.waits() {
		fmt.Printf("The change runs. Follow it with: fk convert %s --status\n", stack)
		return nil
	}
	return follow(ctx, waiting.limit(), "fk convert "+stack+" --status", func(ctx context.Context) (progress, error) {
		response, err := read(ctx, c.stacks.Get, &pb.StackServiceGetRequest{Name: stack})
		if err != nil {
			return progress{}, err
		}
		conversion := response.GetStack().GetConversion()
		result := progress{
			steps: []step{{name: stack, tone: active, text: conversionText(conversion), report: conversionText(conversion)}},
			late:  exitError{exitUnfinished, fmt.Errorf("the change continues. `fk convert %s --status` shows its state", stack)},
		}
		switch conversion.GetState() {
		case wanted:
			result.steps[0].tone, result.done = good, true
		case pb.ConversionState_CONVERSION_STATE_FAILED:
			result.steps[0].tone, result.err = bad, exitError{exitUnfinished, errors.New("the stack has its old containers")}
		}
		return result, nil
	})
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
		return "Conversion undone. Check the current state of the old containers."
	case pb.ConversionState_CONVERSION_STATE_SUCCEEDED:
	default:
		return "Conversion state unknown. Refresh before continuing."
	}
	text := "Conversion succeeded. Check current health with fk status and test the app. Save the new manifest with fk export."
	if names := conversion.GetOldContainers(); len(names) > 0 {
		text += "\nThe old containers are stopped: " + strings.Join(names, ", ") + ". Keep them for undo."
	}
	return text
}
