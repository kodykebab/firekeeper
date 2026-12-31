package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestPowerAdvice(t *testing.T) {
	node := store.Node{Sleep: model.HostSleep{After: 30 * time.Minute}}
	live := nodeState{connectivity: pb.Connectivity_CONNECTIVITY_ONLINE}
	view := &pb.HostSleep{Obstacles: []string{"notes/web is not asleep"}}
	history := metricstore.Power{Awake: 100 * time.Hour, Resumes: []time.Time{time.Unix(90, 0), time.Unix(900, 0)}}
	workloads := []store.Workload{{Intent: model.Intent{WorkloadID: "web", Stack: "notes", Name: "web", Desired: model.DesiredRunning, Container: &model.Container{}}}}
	usage := nodeUsage{hours: make([]time.Time, 100), idle: map[string]metricstore.Idle{"web": {WakeTimes: []time.Time{time.Unix(102, 0), time.Unix(901, 0)}, Wakes: []time.Duration{time.Second, 2 * time.Second}}}}
	report := func() *pb.HostPower { return usage.power(node, live, view, history, workloads) }
	if got := report(); got.GetAdditionalSeconds() != 98*3600+1800 || !strings.Contains(strings.Join(got.RecurringWakes, ""), "notes/web") {
		t.Fatal(got)
	}
	view.Obstacles = append(view.Obstacles, "a backup runs")
	if got := report(); got.AdditionalSeconds != nil || strings.Contains(got.Advice, "consolidation") {
		t.Fatal(got)
	}
	view.Obstacles = view.Obstacles[:1]
	usage.hours = usage.hours[:36]
	if got := report(); got.AdditionalSeconds != nil {
		t.Fatal("insufficient coverage", got)
	}
	live.connectivity = pb.Connectivity_CONNECTIVITY_SLEEPING
	if got := report(); got.State != "Asleep" || got.AdditionalSeconds != nil {
		t.Fatal(got)
	}
}
