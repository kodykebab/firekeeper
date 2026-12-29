package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func insightsCommand() *cobra.Command {
	return &cobra.Command{
		Use: "insights", Short: "Suggest better limits and warn about a full disk", Args: arguments(0, 0),
		Long: "Suggest changes from the use of the last days. Firekeeper makes none of them by itself.",
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.metrics.ListInsights, &pb.ListInsightsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() { printInsights(response.GetInsights()) })
		}),
	}
}

func printInsights(insights []*pb.Insight) {
	if len(insights) == 0 {
		fmt.Println("No suggestions. Firekeeper needs the use of at least three days.")
		return
	}
	rows := [][]string{{"NODE", "WORKLOAD", "WHY", "CHANGE"}}
	for _, insight := range insights {
		workload := "-"
		if insight.GetWorkload() != "" {
			workload = insight.GetStack() + "/" + insight.GetWorkload()
		}
		rows = append(rows, []string{insight.GetNode(), workload, insight.GetText(), orDash(insight.GetChange())})
	}
	table(rows...)
}
