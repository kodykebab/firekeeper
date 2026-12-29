package controller

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestVersionStatus(t *testing.T) {
	checked := model.Intent{Health: &model.HealthCheck{}}
	for name, test := range map[string]struct {
		intent  model.Intent
		summary pb.Summary
		health  pb.Health
		age     time.Duration
		want    string
	}{
		"no check":           {summary: pb.Summary_SUMMARY_RUNNING, want: statusSuccess},
		"no result yet":      {intent: checked, summary: pb.Summary_SUMMARY_RUNNING, want: statusPending},
		"healthy":            {intent: checked, summary: pb.Summary_SUMMARY_RUNNING, health: pb.Health_HEALTH_HEALTHY, want: statusSuccess},
		"slow start":         {intent: checked, summary: pb.Summary_SUMMARY_UNHEALTHY, age: time.Minute, want: statusPending},
		"unhealthy":          {intent: checked, summary: pb.Summary_SUMMARY_UNHEALTHY, age: 3 * time.Minute, want: statusFailure},
		"crash loop":         {summary: pb.Summary_SUMMARY_BLOCKED, want: statusFailure},
		"node offline":       {summary: pb.Summary_SUMMARY_UNKNOWN, age: time.Hour, want: statusPending},
		"asleep":             {intent: checked, summary: pb.Summary_SUMMARY_ASLEEP, want: statusSuccess},
		"task with old fail": {summary: pb.Summary_SUMMARY_FAILED, want: statusSuccess},
	} {
		view := &pb.Workload{Summary: test.summary, Status: &pb.WorkloadStatus{Health: test.health}}
		if state, description := versionStatus(test.intent, view, test.age); state != test.want {
			t.Errorf("%s: %s %s, want %s", name, state, description, test.want)
		}
	}
}

func TestSettledStatus(t *testing.T) {
	status := func(deploy, state string) store.CommitStatus {
		return store.CommitStatus{Commit: "a", DeployID: deploy, State: state}
	}
	for name, test := range map[string]struct {
		before, wanted store.CommitStatus
		want           bool
	}{
		"nothing sent yet":              {store.CommitStatus{}, status("1", statusPending), false},
		"the same":                      {status("1", statusPending), status("1", statusPending), true},
		"a good version fails later":    {status("1", statusSuccess), status("1", statusFailure), true},
		"a restart of the controller":   {status("1", statusFailure), status("1", statusPending), true},
		"a failed version runs at last": {status("1", statusFailure), status("1", statusSuccess), false},
		"another build of the commit":   {status("1", statusSuccess), status("2", statusPending), false},
	} {
		if got := settles(test.before, test.wanted); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
