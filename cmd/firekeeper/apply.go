package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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
		fmt.Printf("%s on %s\n", stack.GetStack(), stack.GetNode())
		if stack.GetPlacement() != "" {
			fmt.Printf("  Firekeeper chose %s: %s\n", stack.GetNode(), stack.GetPlacement())
		}
		for _, workload := range stack.GetWorkloads() {
			line := fmt.Sprintf("  %-8s %s", word(workload.GetChange(), "PLANNED_CHANGE_"), workload.GetName())
			switch workload.GetChange() {
			case pb.PlannedChange_PLANNED_CHANGE_NONE:
				line = "  no change " + workload.GetName()
			case pb.PlannedChange_PLANNED_CHANGE_NOT_IN_MANIFEST:
				line = "  not in manifest, stays as it is: " + workload.GetName()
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
			fmt.Println("  update   the backups of the stack")
		}
		if stack.GetChangesLinks() {
			changes = true
			fmt.Println("  update   the links of the stack")
		}
		if stack.GetChangesPreviews() {
			changes = true
			fmt.Println("  update   the previews of the stack")
		}
		if stack.GetChangesReplacement() {
			changes = true
			fmt.Println("  update   replace_on_unreachable of the stack")
		}
		for _, warning := range stack.GetWarnings() {
			fmt.Println("  warning:", warning)
		}
	}
	return changes
}

func printVariables(verb string, names []string) {
	if len(names) > 0 {
		fmt.Printf("           %s the variables %s\n", verb, strings.Join(names, ", "))
	}
}

type waitOptions struct {
	wait    bool
	timeout time.Duration
}

func (o *waitOptions) register(command *cobra.Command) {
	command.Flags().BoolVar(&o.wait, "wait", false, "wait until the change is complete")
	command.Flags().DurationVar(&o.timeout, "timeout", 2*time.Minute, "longest wait")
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
			return c.apply(command.Context(), text, pull, yes, waiting)
		}),
	}
	command.Flags().StringVarP(&file, "file", "f", "", "manifest file")
	command.Flags().BoolVar(&pull, "pull", false, "look for newer images of the same tags")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

func (c *client) apply(ctx context.Context, text string, pull, yes bool, waiting waitOptions) error {
	plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: text, Pull: pull})
	if err != nil {
		return err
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
	request := &pb.ApplyRequest{Manifest: text, Pull: pull, Databases: databases, Revisions: map[string]uint64{}, Nodes: map[string]string{}}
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

// finish prints the jobs, and waits for them when the user asked for it.
func (c *client) finish(ctx context.Context, jobs []string, waiting waitOptions) error {
	if len(jobs) == 0 {
		fmt.Println("Nothing to change.")
		return nil
	}
	if !waiting.wait {
		fmt.Printf("Saved. Follow it with: fk job %s\n", jobs[0])
		return nil
	}
	deadline := time.Now().Add(waiting.timeout)
	for _, id := range jobs {
		if err := c.wait(ctx, id, deadline); err != nil {
			return err
		}
	}
	return nil
}

func (c *client) wait(ctx context.Context, id string, deadline time.Time) error {
	for {
		response, err := read(ctx, c.jobs.Get, &pb.JobServiceGetRequest{Id: id})
		if err != nil {
			return err
		}
		job := response.GetJob()
		name := fmt.Sprintf("%s of %s/%s", job.GetKind(), job.GetStack(), job.GetWorkload())
		switch job.GetState() {
		case pb.JobState_JOB_STATE_SUCCEEDED:
			fmt.Println(name, "is complete")
			return nil
		case pb.JobState_JOB_STATE_BLOCKED, pb.JobState_JOB_STATE_FAILED, pb.JobState_JOB_STATE_SUPERSEDED:
			return exitError{exitUnfinished, fmt.Errorf("%s is %s: %s %s", name, word(job.GetState(), "JOB_STATE_"), job.GetReason(), job.GetDetail())}
		}
		if time.Now().After(deadline) {
			return exitError{exitUnfinished, fmt.Errorf("%s is still %s and continues. `fk status` shows the reason", name, word(job.GetState(), "JOB_STATE_"))}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
