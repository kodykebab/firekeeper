package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func discoverCommand() *cobra.Command {
	var node string
	command := &cobra.Command{
		Use: "discover [ID]", Short: "Show the containers and VMs that Firekeeper does not manage", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.discovery.List, &pb.DiscoveryServiceListRequest{Node: node})
			if err != nil {
				return err
			}
			for _, failed := range response.GetFailedRuntimes() {
				fmt.Fprintf(os.Stderr, "fk: the runtime %s on %s did not answer\n", failed.GetRuntime(), failed.GetNode())
			}
			if len(given) == 0 {
				return show(command, response, func() { printDiscovered(response.GetWorkloads()) })
			}
			for _, workload := range response.GetWorkloads() {
				if workload.GetId() == given[0] {
					return show(command, workload, func() { printDetails(workload) })
				}
			}
			return usageError("no discovered workload has the ID %s", given[0])
		}),
	}
	command.Flags().StringVar(&node, "node", "", "only this node")
	return command
}

func printDiscovered(workloads []*pb.Discovered) {
	rows := [][]string{{"ID", "NODE", "NAME", "KIND", "STATE", "OBSERVED", "ORIGIN", "IMAGE"}}
	for _, workload := range workloads {
		observed := "no"
		if workload.GetObserved() {
			observed = "yes"
		}
		rows = append(rows, []string{
			workload.GetId(), workload.GetNode(), workload.GetName(), word(workload.GetKind(), "WORKLOAD_KIND_"), discoveredState(workload),
			observed, origin(workload), workload.GetImage(),
		})
	}
	table(rows...)
}

func printDetails(workload *pb.Discovered) {
	limit := "none"
	if bytes := workload.GetMemoryLimitBytes(); bytes > 0 {
		limit = amount(float64(bytes), "bytes")
	}
	list := func(values []string) string { return strings.Join(values, ", ") }
	facts(
		[]string{"Name", workload.GetName()}, []string{"Node", workload.GetNode()}, []string{"Runtime", workload.GetRuntime()},
		[]string{"State", discoveredState(workload)}, []string{"Started", localTime(workload.GetStartedAt())}, []string{"Image", workload.GetImage()},
		[]string{"Origin", origin(workload)}, []string{"Ports", list(workload.GetPorts())}, []string{"Mounts", list(workload.GetMounts())},
		[]string{"Networks", list(workload.GetNetworks())}, []string{"Restart", workload.GetRestartPolicy()}, []string{"Memory limit", limit},
		[]string{"Environment", list(workload.GetEnvironmentNames())},
		[]string{"Service", workload.GetComposeService()}, []string{"Depends on", list(workload.GetDependsOn())},
		[]string{"Cannot manage", workload.GetTakeoverProblem()}, []string{"Project blocked", workload.GetProjectProblem()},
	)
	if workload.GetProjectVersion() != "" && workload.GetCanAdminister() {
		fmt.Println("Review the whole project with fk adopt --project", workload.GetId())
	}
}

func discoveredState(workload *pb.Discovered) string {
	text := word(workload.GetState(), "OBSERVED_STATE_")
	if !workload.GetFresh() {
		return fmt.Sprintf("unknown (was %s %s ago)", text, age(workload.GetAge()))
	}
	return text
}

func origin(workload *pb.Discovered) string {
	switch {
	case workload.GetComposeProject() != "":
		return "compose " + workload.GetComposeProject()
	case workload.GetVagrantDirectory() != "":
		return "vagrant " + workload.GetVagrantDirectory()
	}
	return "-"
}

func observeCommand() *cobra.Command {
	return &cobra.Command{
		Use: "observe ID", Short: "Add the metrics, events and logs of a discovered workload. Firekeeper never changes it", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.discovery.Observe, &pb.ObserveRequest{Id: given[0]})
			return err
		}),
	}
}

func unobserveCommand() *cobra.Command {
	return &cobra.Command{
		Use: "unobserve ID", Short: "Stop to observe a workload", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.discovery.Unobserve, &pb.UnobserveRequest{Id: given[0]})
			return err
		}),
	}
}

// logSource returns the ID of an observed workload, or of the managed one with the name.
func (c *client) logSource(ctx context.Context, name string) (string, error) {
	response, err := read(ctx, c.discovery.List, &pb.DiscoveryServiceListRequest{})
	if err != nil {
		return "", err
	}
	for _, workload := range response.GetWorkloads() {
		if workload.GetId() == name && !workload.GetObserved() {
			return "", usageError("the workload is not observed. Run `fk observe %s` first", name)
		}
		if workload.GetId() == name {
			return name, nil
		}
	}
	workload, err := c.findOne(ctx, name)
	return workload.GetId(), err
}
