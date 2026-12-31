package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func testDashboard(workloads ...*pb.Workload) dashboard {
	return dashboard{width: 100, height: 20, spinner: newSpinner(), cluster: cluster{at: time.Now(), workloads: workloads}}
}

func testWorkload(name string, summary pb.Summary) *pb.Workload {
	return &pb.Workload{Id: name, Stack: "shop", Name: name, Node: "arch", Kind: pb.WorkloadKind_WORKLOAD_KIND_CONTAINER, Desired: pb.DesiredState_DESIRED_STATE_RUNNING, Summary: summary, Fresh: true}
}

func updated(t *testing.T, d dashboard, message tea.Msg) (dashboard, tea.Cmd) {
	t.Helper()
	model, next := d.Update(message)
	return model.(dashboard), next
}

// A refresh can move or remove rows. The next key must not act on another app than the marked one.
func TestSelectionStaysOnItsApp(t *testing.T) {
	web, worker, cache := testWorkload("web", pb.Summary_SUMMARY_RUNNING), testWorkload("worker", pb.Summary_SUMMARY_RUNNING), testWorkload("cache", pb.Summary_SUMMARY_BLOCKED)
	d := testDashboard(web, worker)
	d, _ = updated(t, d, press("j"))
	d, _ = updated(t, d, cluster{at: time.Now(), workloads: []*pb.Workload{cache, web, worker}})
	if got := d.workload().GetName(); got != "worker" {
		t.Errorf("the selection moved to %s", got)
	}
}

func TestStopNeedsAYes(t *testing.T) {
	d := testDashboard(testWorkload("web", pb.Summary_SUMMARY_RUNNING))
	asked, next := updated(t, d, press("x"))
	if next != nil || asked.prompt == nil || !strings.Contains(asked.View().Content, "Stop shop/web?") {
		t.Fatalf("a stop needs a question first:\n%s", asked.View().Content)
	}
	if refused, next := updated(t, asked, press("enter")); next != nil || refused.prompt != nil {
		t.Error("enter alone must not stop the app")
	}
	if agreed, next := updated(t, asked, press("y")); next == nil || agreed.prompt != nil {
		t.Error("a yes must stop the app")
	}
}

func TestLostControllerKeepsTheLastState(t *testing.T) {
	d, next := updated(t, testDashboard(testWorkload("web", pb.Summary_SUMMARY_RUNNING)), cluster{err: errors.New("no route to host")})
	if text := d.View().Content; !strings.Contains(text, "shop/web") || !strings.Contains(text, "No route to host. You see the state of 0s ago.") {
		t.Errorf("got\n%s", text)
	}
	if next == nil {
		t.Error("the dashboard must try again")
	}
}

func TestDashboardJobs(t *testing.T) {
	d := testDashboard()
	d.cluster.jobs = []*pb.Job{{Id: "one", Stack: "notes", Workload: "web", Kind: "deploy", State: pb.JobState_JOB_STATE_WAITING, Detail: "waiting for a host"}}
	d, _ = updated(t, d, press("4"))
	d, _ = updated(t, d, press("enter"))
	if text := d.View().Content; !d.details || !strings.Contains(text, "notes/web") || !strings.Contains(text, "Waiting for a host.") {
		t.Fatal(text)
	}
	d, _ = updated(t, d, cluster{at: time.Now(), jobs: []*pb.Job{{Id: "two", Stack: "second", Workload: "web"}}})
	if d.details || !strings.Contains(d.View().Content, "second/web") {
		t.Fatal("the vanished job must close its details")
	}
	d, _ = updated(t, d, cluster{at: time.Now(), scoped: true})
	if !strings.Contains(d.View().Content, "cluster viewer") {
		t.Fatal(d.View().Content)
	}
}

func TestDashboardFitsTheTerminal(t *testing.T) {
	inTerminal(t)
	var workloads []*pb.Workload
	for index := range 50 {
		workload := testWorkload(fmt.Sprintf("worker-%d", index), pb.Summary_SUMMARY_BLOCKED)
		workload.Advice = strings.Repeat("Read the logs. ", 20)
		workloads = append(workloads, workload)
	}
	for _, size := range [][2]int{{200, 60}, {80, 24}, {30, 8}, {10, 3}} {
		d := testDashboard(workloads...)
		d.selected[appSection] = "shop/worker-49"
		d.width, d.height = size[0], size[1]
		for _, details := range []bool{false, true} {
			d.details = details
			text := strings.Split(d.View().Content, "\n")
			if len(text) > d.height {
				t.Errorf("%v: %d lines", size, len(text))
			}
			for _, line := range text {
				if lipgloss.Width(line) > d.width {
					t.Errorf("%v: this line is too long: %q", size, line)
				}
			}
		}
		if d.details = false; d.height >= 24 && !strings.Contains(d.View().Content, "❯ shop/worker-49") {
			t.Errorf("%v: the selected row is not visible", size)
		}
	}
}

func TestLogViewShowsOnlyText(t *testing.T) {
	logs := newLogView(t.Context(), "shop/web", 80, 10)
	logs.receive(logged{view: logs, text: "\x1b[2J\x1b[31mred\x1b[0m\r\nha"})
	logs.receive(logged{view: logs, text: "lf\n\x07"})
	if got := strings.Join(logs.lines, "|"); got != "red|half|" {
		t.Errorf("got %q", got)
	}
	logs.receive(logged{view: logs, text: strings.Repeat("line\n", 2*maximumLogLines)})
	if len(logs.lines) != maximumLogLines {
		t.Errorf("%d lines stay in memory", len(logs.lines))
	}
	if next := logs.receive(logged{view: newLogView(t.Context(), "shop/old", 80, 10), text: "old"}); next != nil {
		t.Error("the output of a closed view must not come back")
	}
}
