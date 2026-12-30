package main

import (
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func idleCommand() *cobra.Command {
	var days uint
	command := &cobra.Command{
		Use: "idle", Short: "Show how long the idle workloads slept and how fast they woke", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			if days < 1 || days > 90 {
				return usageError("--days must be from 1 to 90")
			}
			response, err := read(command.Context(), c.metrics.ListIdle, &pb.ListIdleRequest{Period: durationpb.New(time.Duration(days) * 24 * time.Hour)})
			if err != nil {
				return err
			}
			return show(command, response, func() { printIdle(response.GetWorkloads()) })
		}),
	}
	command.Flags().UintVar(&days, "days", 7, "number of days to look back")
	return command
}

func printIdle(workloads []*pb.IdleWorkload) {
	if len(workloads) == 0 {
		fmt.Println("No workload has `idle` in its manifest.")
		return
	}
	rows := [][]string{{"WORKLOAD", "NODE", "STATE", "ASLEEP", "WAKES", "WAKE P50", "WAKE P95"}}
	for _, idle := range workloads {
		workload := idle.GetWorkload()
		rows = append(rows, []string{
			workload.GetStack() + "/" + workload.GetName(), workload.GetNode(), markWorkload(workload), sleepShare(idle),
			strconv.FormatUint(uint64(idle.GetWakes()), 10), wakeTime(idle.GetWakeP50()), wakeTime(idle.GetWakeP95()),
		})
	}
	table(rows...)
}

func sleepShare(idle *pb.IdleWorkload) string {
	asleep, awake := idle.GetAsleep().AsDuration(), idle.GetAwake().AsDuration()
	if asleep+awake == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%% (%.1f h)", 100*asleep.Seconds()/(asleep+awake).Seconds(), asleep.Hours())
}

func wakeTime(took *durationpb.Duration) string {
	if took == nil {
		return "-"
	}
	if took.AsDuration() < time.Second {
		return fmt.Sprintf("%d ms", took.AsDuration().Milliseconds())
	}
	return fmt.Sprintf("%.1f s", took.AsDuration().Seconds())
}
