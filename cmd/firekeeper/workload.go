package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// find returns the workloads that a STACK, a STACK/WORKLOAD or a unique workload name means.
func (c *client) find(ctx context.Context, name string) ([]*pb.Workload, error) {
	response, err := read(ctx, c.workloads.List, &pb.WorkloadServiceListRequest{})
	if err != nil {
		return nil, err
	}
	var inStack, named []*pb.Workload
	for _, workload := range response.GetWorkloads() {
		switch name {
		case workload.GetStack() + "/" + workload.GetName():
			return []*pb.Workload{workload}, nil
		case workload.GetStack():
			inStack = append(inStack, workload)
		case workload.GetName():
			named = append(named, workload)
		}
	}
	switch {
	case len(inStack) > 0 && len(named) > 0, len(named) > 1:
		return nil, usageError("%s is not unique. Use STACK/WORKLOAD", name)
	case len(inStack) > 0:
		return inStack, nil
	case len(named) == 1:
		return named, nil
	}
	return nil, usageError("no stack or workload is named %s", name)
}

func (c *client) findOne(ctx context.Context, name string) (*pb.Workload, error) {
	workloads, err := c.find(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(workloads) != 1 {
		return nil, usageError("%s has %d workloads. Use STACK/WORKLOAD", name, len(workloads))
	}
	return workloads[0], nil
}

func targets(workloads []*pb.Workload) []*pb.Target {
	var result []*pb.Target
	for _, workload := range workloads {
		result = append(result, &pb.Target{WorkloadId: workload.GetId(), ExpectedGeneration: workload.GetGeneration()})
	}
	return result
}

func printWorkloads(workloads []*pb.Workload) {
	if isTerminal {
		table(workloadRows(workloads)...)
		return
	}
	rows := [][]string{{"WORKLOAD", "NODE", "STATE", "GENERATION", "REASON"}}
	for _, workload := range workloads {
		rows = append(rows, []string{
			workload.GetStack() + "/" + workload.GetName(), workload.GetNode(), state(workload),
			strconv.FormatUint(workload.GetGeneration(), 10), reason(workload),
		})
	}
	table(rows...)
}

// workloadRows says in words what the table for scripts says with codes.
func workloadRows(workloads []*pb.Workload) [][]string {
	rows := [][]string{{"WORKLOAD", "NODE", "STATE", "REASON"}}
	for _, workload := range workloads {
		rows = append(rows, []string{workload.GetStack() + "/" + workload.GetName(), workload.GetNode(), markWorkload(workload), explanation(workload)})
	}
	return rows
}

func listCommand() *cobra.Command {
	return &cobra.Command{
		Use: "ps [STACK]", Short: "List workloads", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.WorkloadServiceListRequest{}
			if len(given) > 0 {
				request.Stack = given[0]
			}
			response, err := read(command.Context(), c.workloads.List, request)
			if err != nil {
				return err
			}
			return show(command, response, func() { printWorkloads(response.GetWorkloads()) })
		}),
	}
}

func showCommand() *cobra.Command {
	return &cobra.Command{
		Use: "show STACK/WORKLOAD", Short: "Show one workload", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			found, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			response, err := read(command.Context(), c.workloads.Get, &pb.WorkloadServiceGetRequest{Id: found.GetId()})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				facts(workloadFacts(response.GetWorkload())...)
				fmt.Printf("\n%s", response.GetConfiguration())
			})
		}),
	}
}

func workloadFacts(workload *pb.Workload) [][]string {
	status := workload.GetStatus()
	rows := [][]string{
		{"Workload", workload.GetStack() + "/" + workload.GetName()},
		{"ID", workload.GetId()},
		{"Node", workload.GetNode()},
		{"State", markWorkload(workload)},
		{"Observed", age(workload.GetAge()) + " ago"},
		{"Wanted", word(workload.GetDesired(), "DESIRED_STATE_")},
		{"Generation", fmt.Sprintf("%d wanted, %d accepted, %d observed", workload.GetGeneration(), status.GetAcceptedGeneration(), status.GetObservedGeneration())},
	}
	add := func(name, value string) {
		if value != "" {
			rows = append(rows, []string{name, value})
		}
	}
	if status != nil {
		add("Health", strings.TrimPrefix(word(status.GetHealth(), "HEALTH_"), "-"))
		add("Runtime ID", status.GetRuntimeId())
		add("Image", status.GetImageDigest())
		if status.GetStartedAt() != nil {
			add("Started", localTime(status.GetStartedAt()))
		}
		if status.GetAwakeUntil() != nil {
			add("Awake until", localTime(status.GetAwakeUntil()))
		}
		add("Operation", status.GetOperationId())
	} else {
		rows[4][1] = "never"
	}
	if workload.GetFreezeAfter() != nil {
		add("Sleeps after", model.Duration(workload.GetFreezeAfter().AsDuration()).String())
	}
	if workload.GetStopAfter() != nil {
		add("Stops after", model.Duration(workload.GetStopAfter().AsDuration()).String()+" of sleep")
	}
	if workload.GetTask() != nil {
		rows = append(rows, taskRows(workload)...)
	}
	for _, call := range workload.GetStatus().GetCalls() {
		add("Call "+call.GetPath(), describeCall(call))
	}
	if workload.GetIsolated() {
		add("Local network", "blocked")
	}
	add("Address", workload.GetUrl())
	add("Public address", publicAddress(workload))
	add("Reason", reason(workload))
	add("Next step", workload.GetAdvice())
	add("Warning", workload.GetWarning())
	return rows
}

func describeCall(call *pb.CallStatus) string {
	parts := []string{call.GetSchedule()}
	if call.GetNextAt() != nil {
		parts = append(parts, "next "+localTime(call.GetNextAt()))
	}
	if last := call.GetLast(); last != nil {
		parts = append(parts, "last "+localTime(last.GetWantedAt())+" "+runResult(last))
	}
	if call.GetMissedAt() != nil {
		parts = append(parts, "missed "+localTime(call.GetMissedAt()))
	}
	return strings.Join(parts, ", ")
}

func runResult(run *pb.TaskRun) string {
	if run.GetProblem() != "" {
		return "FAILED: " + run.GetProblem()
	}
	return "complete"
}

func taskRows(workload *pb.Workload) [][]string {
	schedule := workload.GetTask().GetSchedule()
	if schedule == "" {
		schedule = "only on request"
	}
	rows := [][]string{{"Schedule", schedule}, {"Timeout", model.Duration(workload.GetTask().GetTimeout().AsDuration()).String()}}
	status := workload.GetStatus().GetTask()
	if status.GetNextAt() != nil {
		rows = append(rows, []string{"Next run", localTime(status.GetNextAt())})
	}
	if last := status.GetLast(); last != nil {
		rows = append(rows, []string{"Last run", localTime(last.GetWantedAt()) + ", " + runResult(last)})
	}
	if status.GetMissedAt() != nil {
		rows = append(rows, []string{"Missed run", localTime(status.GetMissedAt())})
	}
	return rows
}

func publicAddress(workload *pb.Workload) string {
	if workload.GetPublicProblem() != "" {
		return "not open. " + workload.GetPublicProblem()
	}
	return workload.GetPublicUrl()
}

func keepAwakeCommand() *cobra.Command {
	return &cobra.Command{
		Use: "keep-awake STACK/WORKLOAD DURATION", Short: "Keep an idle workload awake, such as for 2h. 0 lets it sleep again", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			duration, err := time.ParseDuration(given[1])
			if err != nil {
				return usageError("%s is not a duration such as 30m or 2h", given[1])
			}
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			response, err := change(command.Context(), c, c.workloads.KeepAwake, &pb.KeepAwakeRequest{WorkloadId: workload.GetId(), Duration: durationpb.New(duration)})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if duration == 0 {
					fmt.Println("The workload may sleep again.")
					return
				}
				fmt.Printf("The workload stays awake until %s.\n", localTime(response.GetUntil()))
			})
		}),
	}
}

// changeCommand builds a command that changes all workloads of a target.
func changeCommand(use, summary string, run func(context.Context, *client, []*pb.Workload) ([]string, error)) *cobra.Command {
	var waiting waitOptions
	command := &cobra.Command{
		Use: use + " STACK[/WORKLOAD]", Short: summary, Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workloads, err := c.find(command.Context(), given[0])
			if err != nil {
				return err
			}
			for _, workload := range workloads {
				if workload.GetWarning() != "" {
					fmt.Println(warned(workload.GetStack() + "/" + workload.GetName() + ": " + workload.GetWarning()))
				}
			}
			jobs, err := run(command.Context(), c, workloads)
			if err != nil {
				return err
			}
			return c.finish(command.Context(), jobs, waiting)
		}),
	}
	waiting.register(command)
	return command
}

func startCommand() *cobra.Command {
	return changeCommand("start", "Start workloads", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		response, err := change(ctx, c, c.workloads.Start, &pb.StartRequest{Targets: targets(workloads)})
		return response.GetJobIds(), err
	})
}

func stopCommand() *cobra.Command {
	var force, yes bool
	command := changeCommand("stop", "Stop workloads gracefully", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		if force {
			if len(workloads) != 1 {
				return nil, usageError("--force needs exactly one workload")
			}
			if err := confirm(ctx, "A forced stop can damage data. Kill "+workloads[0].GetStack()+"/"+workloads[0].GetName()+"?", yes); err != nil {
				return nil, err
			}
		}
		response, err := change(ctx, c, c.workloads.Stop, &pb.StopRequest{Targets: targets(workloads), Force: force})
		return response.GetJobIds(), err
	})
	command.Flags().BoolVar(&force, "force", false, "kill the workload (admin)")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask before a forced stop")
	return command
}

func restartCommand() *cobra.Command {
	return changeCommand("restart", "Stop and start workloads", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		response, err := change(ctx, c, c.workloads.Restart, &pb.RestartRequest{Targets: targets(workloads)})
		return response.GetJobIds(), err
	})
}

func runCommand() *cobra.Command {
	return changeCommand("run", "Run a task now", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		if len(workloads) != 1 {
			return nil, usageError("the command needs one task. Use STACK/WORKLOAD")
		}
		response, err := change(ctx, c, c.workloads.Run, &pb.RunRequest{Target: targets(workloads)[0]})
		return response.GetJobIds(), err
	})
}

func retryCommand() *cobra.Command {
	return changeCommand("retry", "Try again with new limits", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		response, err := change(ctx, c, c.workloads.Retry, &pb.RetryRequest{Targets: targets(workloads)})
		return response.GetJobIds(), err
	})
}

func resolveCommand() *cobra.Command {
	return changeCommand("resolve", "Confirm that you checked an operation with an unknown result", func(ctx context.Context, c *client, workloads []*pb.Workload) ([]string, error) {
		if len(workloads) != 1 || workloads[0].GetStatus().GetOperationId() == "" {
			return nil, usageError("the command needs one workload with an unresolved operation")
		}
		response, err := change(ctx, c, c.workloads.Resolve, &pb.ResolveRequest{
			Target: targets(workloads)[0], OperationId: workloads[0].GetStatus().GetOperationId(),
		})
		return response.GetJobIds(), err
	})
}
