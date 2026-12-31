package main

import (
	"fmt"
	"strings"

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
	command.AddCommand(insightsMemoryCommand(), insightReviewCommand())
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

func insightReviewCommand() *cobra.Command {
	var apply, yes bool
	var waiting waitOptions
	command := &cobra.Command{Use: "review STACK/WORKLOAD memory|cpu|idle", Short: "Review a current suggestion and optionally apply it", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, args []string) error {
			stack, workload, ok := strings.Cut(args[0], "/")
			if !ok || stack == "" || workload == "" {
				return usageError("name a stack/workload")
			}
			ctx := command.Context()
			report, err := read(ctx, c.metrics.ListInsights, &pb.ListInsightsRequest{})
			if err != nil {
				return err
			}
			for _, insight := range report.Insights {
				if insight.Stack != stack || insight.Workload != workload {
					continue
				}
				var setting string
				switch insight.Kind {
				case pb.InsightKind_INSIGHT_KIND_LESS_MEMORY, pb.InsightKind_INSIGHT_KIND_MORE_MEMORY:
					setting = "memory"
				case pb.InsightKind_INSIGHT_KIND_MORE_PROCESSOR:
					setting = "cpu"
				case pb.InsightKind_INSIGHT_KIND_UNUSED, pb.InsightKind_INSIGHT_KIND_LONGER_AWAKE:
					setting = "idle"
				default:
					continue
				}
				if args[1] != setting {
					continue
				}
				draft, err := read(ctx, c.metrics.ReviewInsight, &pb.ReviewInsightRequest{Stack: stack, Workload: workload, Kind: insight.Kind})
				if err != nil {
					return err
				}
				plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: draft.Manifest})
				if err != nil {
					return err
				}
				if len(plan.Stacks) != 1 || plan.Stacks[0].Stack != stack || plan.Stacks[0].Revision != draft.Revision {
					return fmt.Errorf("the stack changed. Review its suggestions again")
				}
				fmt.Println(draft.Reason)
				fmt.Printf("%s: %s\n", args[0], draft.Setting)
				if !printPlan(plan) || !apply {
					return nil
				}
				if err := confirm(ctx, "Apply this suggestion?", yes); err != nil {
					return err
				}
				jobs, err := c.save(ctx, plan, draft.Manifest, false)
				if err != nil {
					return err
				}
				return c.finish(ctx, jobs, waiting)
			}
			return usageError("no current %s suggestion for %s. Check fk insights", args[1], args[0])
		})}
	command.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the change with --apply")
	command.Flags().BoolVar(&apply, "apply", false, "ask before applying the reviewed change")
	waiting.register(command)
	return command
}
