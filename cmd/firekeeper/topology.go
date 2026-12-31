package main

import (
	"fmt"
	"strings"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/spf13/cobra"
)

func topologyCommand() *cobra.Command {
	var view string
	cmd := &cobra.Command{Use: "topology [ITEM]", Short: "Explore hosts, apps and their connections", Args: arguments(0, 1), RunE: withClient(func(cmd *cobra.Command, c *client, args []string) error {
		result, err := read(cmd.Context(), c.metrics.ListTopology, &pb.ListTopologyRequest{View: view})
		if err != nil {
			return err
		}
		if len(args) > 0 {
			keep := map[string]bool{args[0]: true}
			edges := result.Connections[:0]
			for _, e := range result.Connections {
				if e.Source == args[0] || e.Target == args[0] {
					keep[e.Source], keep[e.Target] = true, true
					edges = append(edges, e)
				}
			}
			result.Connections = edges
			items := result.Items[:0]
			for _, item := range result.Items {
				if keep[item.Id] {
					items = append(items, item)
				}
			}
			if len(items) == 0 {
				return fmt.Errorf("no visible item %s in %s", args[0], view)
			}
			result.Items = items
		}
		return show(cmd, result, func() {
			rows := [][]string{{"ITEM", "KIND", "STATE", "DETAIL"}}
			for _, item := range result.Items {
				var detail []string
				if item.CpuPercent != nil {
					detail = append(detail, "CPU "+amount(*item.CpuPercent, "percent"))
				}
				if item.UsedBytes != nil {
					detail = append(detail, amount(float64(*item.UsedBytes), "bytes")+" used")
				}
				if item.MemoryBytes > 0 {
					detail = append(detail, amount(float64(item.MemoryBytes), "bytes"))
				}
				if item.Detail != "" {
					detail = append(detail, item.Detail)
				}
				rows = append(rows, []string{item.Id, item.Kind, orDash(item.State), strings.Join(detail, " · ")})
			}
			table(rows...)
			edges := [][]string{{"FROM", "RELATION", "TO"}}
			for _, e := range result.Connections {
				edges = append(edges, []string{e.Source, e.Relation, e.Target})
			}
			if len(edges) > 1 {
				table(edges...)
			}
		})
	})}
	cmd.Flags().StringVar(&view, "view", "physical", "physical, dependencies, network, storage or health")
	return cmd
}
