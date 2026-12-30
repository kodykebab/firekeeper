package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func statusCommand() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show nodes, stacks and problems", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			nodes, err := read(command.Context(), c.nodes.List, &pb.NodeServiceListRequest{})
			if err != nil {
				return err
			}
			workloads, err := read(command.Context(), c.workloads.List, &pb.WorkloadServiceListRequest{})
			if err != nil {
				return err
			}
			if asJSON, _ := command.Flags().GetBool("json"); asJSON {
				if err := show(command, nodes, nil); err != nil {
					return err
				}
				return show(command, workloads, nil)
			}
			printNodes(nodes.GetNodes())
			fmt.Println()
			printWorkloads(workloads.GetWorkloads())
			printProblems(workloads.GetWorkloads())
			return nil
		}),
	}
}

func printProblems(workloads []*pb.Workload) {
	for _, workload := range workloads {
		if workload.GetAdvice() != "" {
			printProblem(bad, workload, reason(workload), workload.GetAdvice())
		}
		if workload.GetWarning() != "" {
			printProblem(warning, workload, "warning", workload.GetWarning())
		}
		if nodes := workload.GetOldNodes(); len(nodes) > 0 {
			printProblem(warning, workload, "warning", "An old copy can still run on "+strings.Join(nodes, " and ")+". The node deletes it when it is back.")
		}
	}
}

func printProblem(as tone, workload *pb.Workload, title, text string) {
	name := workload.GetStack() + "/" + workload.GetName()
	if !isTerminal {
		fmt.Printf("\n%s: %s\n  %s\n", name, title, text)
		return
	}
	fmt.Print("\n" + hanging(paint(as, symbols[as])+" "+paint(strong, name)+"  ", prose(text), terminalWidth()))
}

func exportCommand() *cobra.Command {
	return &cobra.Command{
		Use: "export STACK", Short: "Print a stack as a manifest", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.stacks.Export, &pb.ExportRequest{Name: given[0]})
			if err != nil {
				return err
			}
			return show(command, response, func() { fmt.Print(response.GetManifest()) })
		}),
	}
}

func removeCommand() *cobra.Command {
	var yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "rm STACK[/WORKLOAD]", Short: "Stop and remove workloads. Volume data stays, except that of a preview", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			name, workload, _ := strings.Cut(given[0], "/")
			response, err := read(command.Context(), c.stacks.Get, &pb.StackServiceGetRequest{Name: name})
			if err != nil {
				return err
			}
			stack := response.GetStack()
			targets := slices.DeleteFunc(slices.Clone(stack.GetWorkloads()), func(candidate *pb.Workload) bool { return workload != "" && candidate.GetName() != workload })
			if len(targets) == 0 {
				return usageError("the stack %s has no workload %s", name, workload)
			}
			for _, target := range targets {
				action := "stop and delete the container"
				if target.GetKind() == pb.WorkloadKind_WORKLOAD_KIND_VM {
					action = "end the management, the VM keeps running"
					if target.GetImage() != "" {
						action = "stop and delete the VM, its disk stays"
					}
				}
				if target.GetExisting() {
					action = "end the management, the container stays as it is"
				}
				fmt.Printf("  %s/%s: %s\n", name, target.GetName(), action)
			}
			question := "Volume data stays. Remove these workloads?"
			if slices.ContainsFunc(stack.GetVolumes(), func(volume *pb.Volume) bool { return volume.GetPreview() }) {
				question = "The volumes of this preview are deleted with its last workload. Remove these workloads?"
			}
			if err := confirm(command.Context(), question, yes); err != nil {
				return err
			}
			removed, err := change(command.Context(), c, c.stacks.Remove, &pb.RemoveRequest{Stack: name, Workload: workload, Revision: stack.GetRevision()})
			if err != nil {
				return err
			}
			return c.finish(command.Context(), removed.GetJobIds(), waiting)
		}),
	}
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}
