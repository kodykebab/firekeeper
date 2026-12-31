package main

import (
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/spf13/cobra"
)

func resourcesCommand() *cobra.Command {
	var node string
	command := &cobra.Command{Use: "resources", Short: "Compare node usage with memory limits and host reserves", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			return listResources(command, c, node, "")
		})}
	command.Flags().StringVar(&node, "node", "", "show only this node")
	return command
}

func placementCommand() *cobra.Command {
	command := &cobra.Command{Use: "placement", Short: "Review where a stack can run"}
	command.AddCommand(&cobra.Command{Use: "explain STACK", Short: "Compare move destinations for a saved stack", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, args []string) error {
			return listResources(command, c, "", args[0])
		})})
	return command
}

func listResources(command *cobra.Command, c *client, node, stack string) error {
	result, err := read(command.Context(), c.metrics.ListResources, &pb.ListResourcesRequest{Stack: stack})
	if err != nil {
		return err
	}
	if node != "" {
		var selected *pb.NodeResources
		for _, row := range result.GetNodes() {
			if row.GetNode() == node {
				selected = row
			}
		}
		if selected == nil {
			return usageError("no visible node with this name")
		}
		result.Nodes = []*pb.NodeResources{selected}
	}
	return show(command, result, func() {
		rows := [][]string{{"NODE", "STATE", "CPU", "USED", "CAPACITY", "HOST", "CONTAINERS", "VMs", "OBSERVED", "AVAILABLE"}}
		if stack != "" {
			rows[0] = append(rows[0], "PLACEMENT")
		}
		size := func(n int64) string {
			if n < 0 {
				return "-" + amount(-float64(n), "bytes")
			}
			return amount(float64(n), "bytes")
		}
		for _, r := range result.GetNodes() {
			state, cpu, used, left, capacity := "offline", "-", "-", "unknown", "unknown"
			if r.GetOnline() {
				state = "online"
			}
			if r.CpuPercent != nil {
				cpu = amount(r.GetCpuPercent(), "percent")
			}
			if r.UsedBytes != nil {
				used = size(r.GetUsedBytes())
			}
			if r.AvailableBytes != nil {
				left = size(r.GetAvailableBytes())
			}
			if r.GetCapacityBytes() > 0 {
				capacity = size(r.GetCapacityBytes())
			}
			row := []string{r.GetNode(), state, cpu, used, capacity, size(r.GetReserveBytes()), size(r.GetContainersBytes()), size(r.GetVmsBytes()), size(r.GetObservedBytes()), left}
			if stack != "" {
				row = append(row, r.GetPlacement())
			}
			rows = append(rows, row)
		}
		table(rows...)
	})
}
