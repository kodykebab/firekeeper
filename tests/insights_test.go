package tests

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
)

func (c *cluster) insights(from device) []*pb.Insight {
	c.Helper()
	response, err := from.metrics().ListInsights(c.Context(), connect.NewRequest(&pb.ListInsightsRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetInsights()
}

// TestInsights reads a week of saved metrics.
func TestInsights(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNodeWithVolumes("arch")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "example/web:1")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	workload, node := c.workload("notes").GetId(), c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE).GetId()

	c.stop()
	now := time.Now().Truncate(time.Hour)
	c.changeDatabase("metrics.db", func(database *sql.DB) error {
		for hour := range 160 {
			frame := metrics.Frame{
				metrics.Node: {"disk.free:/": metrics.Value(float64(200-hour) * 1e9), "disk.total:/": metrics.Value(1e12)},
				workload:     {"memory.peak": metrics.Value(5 << 20), "memory.kills": metrics.Value(1)},
			}
			content, err := frame.Encode()
			if err != nil {
				return err
			}
			if _, err := database.Exec("INSERT INTO averages VALUES (3600, ?, ?, ?)", node, now.Add(time.Duration(hour-160)*time.Hour).Unix(), content); err != nil {
				return err
			}
		}
		return nil
	})
	c.changeDatabase("firekeeper.db", func(database *sql.DB) error {
		_, err := database.Exec("UPDATE jobs SET created_at = 1")
		return err
	})
	c.startController()

	found := c.insights(c.admin)
	if len(found) != 2 || found[0].GetKind() != pb.InsightKind_INSIGHT_KIND_DISK_FULL || found[0].GetNode() != "arch" ||
		found[1].GetKind() != pb.InsightKind_INSIGHT_KIND_MORE_MEMORY || found[1].GetWorkloadId() != workload || found[1].GetChange() == "" {
		t.Errorf("the suggestions are %v", found)
	}
	if found := c.insights(c.deviceWith(pb.Role_ROLE_VIEWER)); len(found) != 2 {
		t.Errorf("a viewer sees %v", found)
	}
}

// changeDatabase changes a database of the controller, which must be stopped.
func (c *cluster) changeDatabase(file string, change func(*sql.DB) error) {
	c.Helper()
	database, err := sql.Open("sqlite", filepath.Join(c.configuration.Directory, file))
	if err != nil {
		c.Fatal(err)
	}
	defer database.Close()
	if err := change(database); err != nil {
		c.Fatal(err)
	}
}
