package tests

import (
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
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

	report, err := c.admin.metrics().ListInsights(t.Context(), connect.NewRequest(&pb.ListInsightsRequest{Explain: true}))
	if err != nil || len(report.Msg.GetHistory()) != 1 || !strings.Contains(report.Msg.GetHistory()[0].GetMemory(), "Highest recorded use 5.0 MiB") {
		t.Fatalf("unexpected history %v %v", report, err)
	}
	found := c.insights(c.admin)
	if len(found) != 2 || found[0].GetKind() != pb.InsightKind_INSIGHT_KIND_DISK_FULL || found[0].GetNode() != "arch" ||
		found[1].GetKind() != pb.InsightKind_INSIGHT_KIND_MORE_MEMORY || found[1].GetWorkloadId() != workload || found[1].GetChange() == "" {
		t.Errorf("the suggestions are %v", found)
	}
	if found := c.insights(c.deviceWith(pb.Role_ROLE_VIEWER)); len(found) != 2 {
		t.Errorf("a viewer sees %v", found)
	}
	draft := &pb.ReviewInsightRequest{Stack: "notes", Workload: "web", Kind: pb.InsightKind_INSIGHT_KIND_MORE_MEMORY}
	review, err := c.admin.metrics().ReviewInsight(t.Context(), connect.NewRequest(draft))
	if err != nil || review.Msg.GetRevision() != c.stack("notes").GetRevision() || !strings.Contains(review.Msg.GetManifest(), "128Mi") {
		t.Fatalf("wrong draft: %v %v", review, err)
	}
	_, err = c.deviceWith(pb.Role_ROLE_VIEWER).metrics().ReviewInsight(t.Context(), connect.NewRequest(draft))
	wantCode(t, "review requires admin", err, connect.CodePermissionDenied)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	if out, err := line.command("insights", "review", "notes/web", "memory", "--apply", "--yes").CombinedOutput(); err != nil || !strings.Contains(string(out), "128Mi") {
		t.Fatalf("review: %v %s", err, out)
	}
	if _, err := c.admin.metrics().ReviewInsight(t.Context(), connect.NewRequest(draft)); err == nil {
		t.Fatal("reviewed stale data")
	}

}

func TestInsightSettings(t *testing.T) {
	c := newCluster(t)
	margin := int32(75)
	for _, value := range []*int32{&margin, nil} {
		_, err := c.admin.metrics().SetMemorySuggestions(t.Context(), connect.NewRequest(&pb.SetMemorySuggestionsRequest{Change: change(), Suggestions: pb.MemorySuggestions_MEMORY_SUGGESTIONS_CAREFUL, MarginPercent: value}))
		if err != nil {
			t.Fatal(err)
		}
	}
	c.stop()
	c.startController()
	got, err := c.admin.metrics().GetMemorySuggestions(t.Context(), connect.NewRequest(&pb.GetMemorySuggestionsRequest{}))
	if err != nil || got.Msg.GetMarginPercent() != 75 {
		t.Fatalf("margin after restart: %v %v", got, err)
	}
	margin = 0
	_, err = c.admin.metrics().SetMemorySuggestions(t.Context(), connect.NewRequest(&pb.SetMemorySuggestionsRequest{Change: change(), Suggestions: pb.MemorySuggestions_MEMORY_SUGGESTIONS_CAREFUL, MarginPercent: &margin}))
	wantCode(t, "zero margin", err, connect.CodeInvalidArgument)
}

// recordDisk replaces the metrics of a node with a week in which its disk of 1000 GB changed.
func (c *cluster) recordDisk(nodeID string, freeNow, lostPerDay float64) {
	c.Helper()
	now := time.Now().Truncate(time.Hour)
	c.changeDatabase("metrics.db", func(database *sql.DB) error {
		if _, err := database.Exec("DELETE FROM averages"); err != nil {
			return err
		}
		for hour := range 160 {
			free := freeNow + lostPerDay*float64(159-hour)/24
			content, err := metrics.Frame{metrics.Node: {"disk.free:/": metrics.Value(free * 1e9), "disk.total:/": metrics.Value(1e12)}}.Encode()
			if err != nil {
				return err
			}
			if _, err := database.Exec("INSERT INTO averages VALUES (3600, ?, ?, ?)", nodeID, now.Add(time.Duration(hour-160)*time.Hour).Unix(), content); err != nil {
				return err
			}
		}
		return nil
	})
}

// TestFullDisk follows the disk of the node with the most memory.
func TestFullDisk(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch", func(options *agent.Options) { options.Host.MemoryBytes = 32 << 30 })
	c.addNode("attic")
	node := c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE).GetId()
	service := &inbox{}
	server := httptest.NewServer(service)
	defer server.Close()
	command := c.commandLine(pb.Role_ROLE_ADMIN).command("channel", "set", "webhook", "phone")
	command.Stdin = strings.NewReader(server.URL + "/?key=hidden\n")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	restart := func(freeNow, lostPerDay float64) {
		c.stop()
		c.recordDisk(node, freeNow, lostPerDay)
		c.configuration.MessageDelay = 800 * time.Millisecond
		c.startController()
		c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
		c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	wantPlan := func(node, warning string) {
		t.Helper()
		plan, err := c.plan(c.admin, anywhere("notes", "64Mi", ""))
		if err != nil || plan.GetNode() != node || !strings.Contains(strings.Join(plan.GetWarnings(), " "), warning) {
			t.Errorf("%v, %v, want %s", plan, err, node)
		}
	}
	const messages = "Firekeeper, The disk of / on arch is full in about 4 days"
	restart(400, 120)
	wantPlan("attic", "")
	c.waitFor("the message", func() bool { return service.got() == messages })

	// Only arch has enough memory for a large stack.
	if plan, err := c.plan(c.admin, anywhere("large", "20Gi", "")); err != nil || !strings.Contains(strings.Join(plan.GetWarnings(), " "), "full in about 4 days") {
		t.Errorf("%v, %v", plan, err)
	}
	restart(700, 0)
	wantPlan("arch", "")
	time.Sleep(2 * time.Second)
	if got := service.got(); got != messages {
		t.Errorf("the messages are %s", got)
	}
	restart(400, 120)
	c.waitFor("the next message", func() bool { return service.got() == messages+strings.TrimPrefix(messages, "Firekeeper") })
}

// TestSuggestMove fills one of two nodes.
func TestSuggestMove(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	c.addNode("attic")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	apply := func(stack, memory, more string) {
		t.Helper()
		text := strings.Replace(manifestOf(stack, "arch", "web:1"), "64Mi", memory, 1)
		if _, err := c.apply(c.admin, strings.Replace(text, "workloads:", more+"workloads:", 1)); err != nil {
			t.Fatal(err)
		}
	}
	apply("large", "4Gi", "")
	apply("data", "1Gi", "volumes: { data: { directory: "+c.TempDir()+", filesystem: "+testFilesystem+" } }\n") // it has no backup, so it cannot move
	if found := c.insights(c.admin); len(found) > 0 {
		t.Errorf("arch has enough memory, but: %v", found)
	}
	apply("small", "1500Mi", "")
	found := c.insights(c.deviceWith(pb.Role_ROLE_VIEWER))
	if len(found) != 1 || found[0].GetKind() != pb.InsightKind_INSIGHT_KIND_MOVE_STACK || found[0].GetNode() != "arch" || found[0].GetChange() != "fk move small --to attic" {
		t.Fatalf("the suggestions are %v", found)
	}
	if _, err := c.admin.stacks().PlanMove(t.Context(), connect.NewRequest(&pb.PlanMoveRequest{Stack: "small", Node: "attic"})); err != nil {
		t.Errorf("the suggested move is refused: %v", err)
	}

	line := c.commandLine(pb.Role_ROLE_ADMIN)
	for _, step := range []struct{ arguments, want string }{
		{"insights", "fk move small --to attic"}, {"insights memory", "Careful."}, {"insights memory saving", "Saving."}, {"insights memory", "Saving."}, {"insights memory much", "use careful or saving"},
	} {
		if output, _ := line.command(strings.Fields(step.arguments)...).CombinedOutput(); !strings.Contains(string(output), step.want) {
			t.Errorf("fk %s: want %q in %s", step.arguments, step.want, output)
		}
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
