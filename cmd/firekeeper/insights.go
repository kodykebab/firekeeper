package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func insightsCommand() *cobra.Command {
	var explain bool
	command := &cobra.Command{
		Use: "insights", Short: "Suggest better limits and warn about a full disk", Args: arguments(0, 0),
		Long: "Suggest changes from the use of the last days. Firekeeper makes none of them by itself.",
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.metrics.ListInsights, &pb.ListInsightsRequest{Explain: explain})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				printInsights(response.GetInsights())
				for _, h := range response.GetHistory() {
					fmt.Printf("\n%s on %s\n  Memory  %s\n  CPU     %s\n  %s\n", h.GetWorkload(), h.GetNode(), h.GetMemory(), h.GetCpu(), h.GetPressure())
				}
			})
		}),
	}
	command.Flags().BoolVar(&explain, "explain", false, "include historical usage and projections for each service")
	command.AddCommand(insightsMemoryCommand())
	return command
}

func insightsMemoryCommand() *cobra.Command {
	choices := map[string]pb.MemorySuggestions{"careful": pb.MemorySuggestions_MEMORY_SUGGESTIONS_CAREFUL, "saving": pb.MemorySuggestions_MEMORY_SUGGESTIONS_SAVING}
	var margin int32
	cmd := &cobra.Command{
		Use: "memory [careful|saving]", Short: "Show or change how much memory a suggestion leaves to a container", Args: arguments(0, 1),
		Long: "Careful suggestions count the highest use of a container. Saving ones count its average use, so a peak can end the container.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			var reserve *int32
			if command.Flags().Changed("margin") {
				if len(given) != 1 {
					return usageError("choose careful or saving with --margin")
				}
				reserve = &margin
			}
			if len(given) == 1 {
				choice, known := choices[given[0]]
				if !known {
					return usageError("use careful or saving")
				}
				if _, err := change(command.Context(), c, c.metrics.SetMemorySuggestions, &pb.SetMemorySuggestionsRequest{Suggestions: choice, MarginPercent: reserve}); err != nil {
					return err
				}
			}
			response, err := read(command.Context(), c.metrics.GetMemorySuggestions, &pb.GetMemorySuggestionsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if response.GetMarginPercent() > 0 {
					fmt.Printf("Memory margin: %d%%\n", response.GetMarginPercent())
				}
				if response.GetSuggestions() == pb.MemorySuggestions_MEMORY_SUGGESTIONS_SAVING {
					fmt.Println("Saving. Suggestions count the average use of memory.")
				} else {
					fmt.Println("Careful. Suggestions count the highest use of memory.")
				}
			})
		}),
	}
	cmd.Flags().Int32Var(&margin, "margin", 50, "percent above measured memory for a lower limit (10 to 200)")
	return cmd
}

func printInsights(insights []*pb.Insight) {
	if len(insights) == 0 {
		fmt.Println("No suggestions. Use fk insights --explain to review the available history.")
		return
	}
	rows := [][]string{{"NODE", "WORKLOAD", "WHY", "CHANGE"}}
	for _, insight := range insights {
		workload := "-"
		switch {
		case insight.GetWorkload() != "":
			workload = insight.GetStack() + "/" + insight.GetWorkload()
		case insight.GetStack() != "":
			workload = insight.GetStack()
		}
		rows = append(rows, []string{insight.GetNode(), workload, insight.GetText(), orDash(insight.GetChange())})
	}
	table(rows...)
}
