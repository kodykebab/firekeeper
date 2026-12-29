package controller

import (
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestScrapeText(t *testing.T) {
	value := func(value float64) *pb.Point { return &pb.Point{Value: &value} }
	gap := &pb.Point{GapReason: "OFFLINE"}
	result := scrape{}
	for _, series := range []*pb.Series{
		{Metric: "disk.read:sda", Unit: "bytes/s", Node: "arch", Points: []*pb.Point{value(1), value(2048)}},
		{Metric: "cpu.use", Unit: "percent", Node: "arch", WorkloadId: "w1", Workload: "notes/web", Points: []*pb.Point{value(12.5)}},
		{Metric: "disk.free:/mnt/a \"b\"\\c", Unit: "bytes", Node: "arch", Points: []*pb.Point{value(5e12)}},
		{Metric: "disk.read:sdb", Unit: "bytes/s", Node: "arch", Points: []*pb.Point{gap, value(0)}},
		{Metric: "memory.used", Unit: "bytes", Node: "arch", Points: []*pb.Point{value(1), gap}},
		{Metric: "idle.awake", Unit: "seconds", Node: "arch", WorkloadId: "w1", Workload: "notes/web", Points: []*pb.Point{value(10)}},
		{Metric: "cpu.user", Unit: "percent", Node: "arch"},
	} {
		result.addLast(series)
	}
	want := `# TYPE firekeeper_node_disk_free_bytes gauge
firekeeper_node_disk_free_bytes{node="arch",device="/mnt/a \"b\"\\c"} 5e+12
# TYPE firekeeper_node_disk_read_bytes_per_second gauge
firekeeper_node_disk_read_bytes_per_second{node="arch",device="sda"} 2048
firekeeper_node_disk_read_bytes_per_second{node="arch",device="sdb"} 0
# TYPE firekeeper_workload_cpu_use_percent gauge
firekeeper_workload_cpu_use_percent{node="arch",workload="notes/web",id="w1"} 12.5
`
	if text := string(result.text()); text != want {
		t.Errorf("got\n%s", text)
	}
}
