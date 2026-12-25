package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// topMetrics are the columns of `fk top`.
var topMetrics = []string{
	"cpu.user", "cpu.system", "cpu.load", "cpu.use", "memory.used", "memory.total", "pressure.memory",
	"disk.read", "disk.write", "network.receive", "network.transmit",
}

func topCommand() *cobra.Command {
	return &cobra.Command{
		Use: "top [NODE]", Short: "Show the last sample of each node and workload", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			names := given
			if len(names) == 0 {
				response, err := read(command.Context(), c.nodes.List, &pb.NodeServiceListRequest{})
				if err != nil {
					return err
				}
				for _, node := range response.GetNodes() {
					names = append(names, node.GetName())
				}
			}
			all := &pb.QueryResponse{}
			for _, name := range names {
				response, err := read(command.Context(), c.metrics.Query, &pb.QueryRequest{
					Node: name, WithWorkloads: true, Metrics: topMetrics,
					From: timestamppb.New(time.Now().Add(-time.Minute)), Resolution: pb.Resolution_RESOLUTION_TEN_SECONDS,
				})
				if err != nil {
					return err
				}
				all.Series = append(all.Series, response.GetSeries()...)
			}
			return show(command, all, func() { printTop(all.GetSeries()) })
		}),
	}
}

// latest holds the last value of each metric of one target.
type latest struct {
	node, workload string
	values         map[string]*pb.Series
}

func printTop(all []*pb.Series) {
	var targets []*latest
	for _, series := range all {
		last := len(targets) - 1
		if last < 0 || targets[last].node != series.GetNode() || targets[last].workload != series.GetWorkload() {
			targets = append(targets, &latest{series.GetNode(), series.GetWorkload(), map[string]*pb.Series{}})
			last++
		}
		targets[last].values[series.GetMetric()] = series
	}
	nodes := [][]string{{"NODE", "CPU", "LOAD", "MEMORY", "OF", "MEMORY PRESSURE", "DISK READ", "WRITE", "NETWORK IN", "OUT"}}
	workloads := [][]string{{"WORKLOAD", "NODE", "CPU", "MEMORY", "DISK READ", "WRITE", "NETWORK IN", "OUT"}}
	for _, target := range targets {
		traffic := []string{target.text("disk.read"), target.text("disk.write"), target.text("network.receive"), target.text("network.transmit")}
		if target.workload == "" {
			nodes = append(nodes, append([]string{
				target.node, target.text("cpu.user", "cpu.system"), target.text("cpu.load"), target.text("memory.used"), target.text("memory.total"), target.text("pressure.memory"),
			}, traffic...))
			continue
		}
		workloads = append(workloads, append([]string{target.workload, target.node, target.text("cpu.use"), target.text("memory.used")}, traffic...))
	}
	table(nodes...)
	if len(workloads) > 1 {
		fmt.Println()
		table(workloads...)
	}
}

// text returns the sum of the metrics, or why one of them is missing.
func (l latest) text(names ...string) string {
	sum, unit := 0.0, ""
	for _, name := range names {
		points := l.values[name].GetPoints()
		if len(points) == 0 {
			return "-"
		}
		last := points[len(points)-1]
		if last.Value == nil {
			return strings.ToLower(strings.ReplaceAll(last.GetGapReason(), "_", " "))
		}
		sum, unit = sum+last.GetValue(), l.values[name].GetUnit()
	}
	return amount(sum, unit)
}

func amount(value float64, unit string) string {
	switch unit {
	case "percent":
		return fmt.Sprintf("%.0f%%", value)
	case "bytes", "bytes/s":
		suffix := strings.TrimPrefix(unit, "bytes")
		for _, name := range []string{"B", "KiB", "MiB", "GiB"} {
			if value < 1024 {
				return fmt.Sprintf("%.3g %s%s", value, name, suffix)
			}
			value /= 1024
		}
		return fmt.Sprintf("%.3g TiB%s", value, suffix)
	}
	return fmt.Sprintf("%.2f", value)
}
