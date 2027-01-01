package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func readManifest(path string) (string, error) {
	var content []byte
	var err error
	switch path {
	case "":
		return "", usageError("a manifest is required. Use -f FILE, or -f - for standard input")
	case "-":
		content, err = io.ReadAll(os.Stdin)
	default:
		content, err = os.ReadFile(path)
	}
	if err != nil {
		return "", exitError{exitUsage, err}
	}
	return string(content), nil
}

func diffCommand() *cobra.Command {
	var file string
	var pull bool
	command := &cobra.Command{
		Use: "diff -f FILE", Short: "Show what an apply would change", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			text, err := readManifest(file)
			if err != nil {
				return err
			}
			plan, err := read(command.Context(), c.stacks.Plan, &pb.PlanRequest{Manifest: text, Pull: pull})
			if err != nil {
				return err
			}
			return show(command, plan, func() { printPlan(plan) })
		}),
	}
	command.Flags().StringVarP(&file, "file", "f", "", "manifest file")
	command.Flags().BoolVar(&pull, "pull", false, "look for newer images of the same tags")
	return command
}

// printPlan reports whether the plan changes anything.
func printPlan(plan *pb.PlanResponse) (changes bool) {
	for _, stack := range plan.GetStacks() {
		fmt.Printf("%s on %s\n", paint(strong, stack.GetStack()), stack.GetNode())
		if stack.GetPlacement() != "" {
			fmt.Printf("  Firekeeper chose %s: %s\n", stack.GetNode(), stack.GetPlacement())
		}
		for _, other := range stack.GetAlternatives() {
			fmt.Println("  ", other)
		}
		for _, workload := range stack.GetWorkloads() {
			line := "  " + paint(changeTones[workload.GetChange()], fmt.Sprintf("%-8s", word(workload.GetChange(), "PLANNED_CHANGE_"))) + " " + workload.GetName()
			switch workload.GetChange() {
			case pb.PlannedChange_PLANNED_CHANGE_NONE:
				line = paint(faint, "  no change "+workload.GetName())
			case pb.PlannedChange_PLANNED_CHANGE_NOT_IN_MANIFEST:
				line = paint(faint, "  not in manifest, stays as it is: "+workload.GetName())
			default:
				changes = true
			}
			if len(workload.GetFields()) > 0 {
				line += " (" + strings.Join(workload.GetFields(), ", ") + ")"
			}
			if workload.GetReplacesContainer() {
				line += ", needs a new container"
			}
			fmt.Println(line)
			printVariables("adds", workload.GetAddedVariables())
			printVariables("changes", workload.GetChangedVariables())
			printVariables("removes", workload.GetRemovedVariables())
		}
		if stack.GetChangesBackup() {
			changes = true
			fmt.Println("  " + paint(active, "update") + "   the backups of the stack")
		}
		if stack.GetChangesLinks() {
			changes = true
			fmt.Println("  " + paint(active, "update") + "   the links of the stack")
		}
		if stack.GetChangesPreviews() {
			changes = true
			fmt.Println("  " + paint(active, "update") + "   the previews of the stack")
		}
		if stack.GetChangesPlacement() {
			changes = true
			fmt.Println("  update placement rules")
		}
		if stack.GetChangesReplacement() {
			changes = true
			fmt.Println("  " + paint(active, "update") + "   replace_on_unreachable of the stack")
		}
		for _, warning := range stack.GetWarnings() {
			fmt.Println("  " + warned(warning))
		}
	}
	return changes
}

func printVariables(verb string, names []string) {
	if len(names) > 0 {
		fmt.Printf("           %s the variables %s\n", verb, strings.Join(names, ", "))
	}
}

func applyCommand() *cobra.Command {
	var file string
	var pull, yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "apply -f FILE", Short: "Save the stacks of a manifest", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			text, err := readManifest(file)
			if err != nil {
				return err
			}
			return c.apply(command.Context(), text, pull, yes, waiting, "")
		}),
	}
	command.Flags().StringVarP(&file, "file", "f", "", "manifest file")
	command.Flags().BoolVar(&pull, "pull", false, "look for newer images of the same tags")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

func (c *client) apply(ctx context.Context, text string, pull, yes bool, waiting waitOptions, version string) error {
	plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: text, Pull: pull, TakeoverVersion: version})
	if err != nil {
		return err
	}
	if plan.GetTakeoverVersion() != version {
		return usageError("the controller did not verify the takeover. Review discovery again")
	}
	changes := printPlan(plan)
	if changes {
		if err := confirm(ctx, "Apply these changes?", yes); err != nil {
			return err
		}
	}
	jobs, err := c.save(ctx, plan, text, pull)
	if err != nil {
		return err
	}
	if changes && len(jobs) == 0 {
		fmt.Println("Saved.") // only the backups or the links changed, which needs no job
		return nil
	}
	return c.finish(ctx, jobs, waiting)
}

// save applies a manifest when nothing changed since its plan. It returns the jobs.
func (c *client) save(ctx context.Context, plan *pb.PlanResponse, text string, pull bool, databases ...*pb.NewDatabase) ([]string, error) {
	request := &pb.ApplyRequest{TakeoverVersion: plan.GetTakeoverVersion(), Manifest: text, Pull: pull, Databases: databases, Revisions: map[string]uint64{}, Nodes: map[string]string{}}
	for _, stack := range plan.GetStacks() {
		request.Revisions[stack.GetStack()], request.Nodes[stack.GetStack()] = stack.GetRevision(), stack.GetNode()
	}
	response, err := change(ctx, c, c.stacks.Apply, request)
	if err != nil {
		return nil, err
	}
	for _, node := range response.GetOfflineNodes() {
		fmt.Printf("%s is offline. The change waits until it connects.\n", node)
	}
	return response.GetJobIds(), nil
}
