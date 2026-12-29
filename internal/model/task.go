package model

import (
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// Task makes a container run to its end, at set times or on request.
type Task struct {
	// Schedule is a cron expression in the local time of the node. Without one, the task runs only on request.
	Schedule string `json:"schedule,omitempty"`
	// Timeout is how long a run can take before the agent stops it.
	Timeout Duration `json:"timeout"`
}

// Next returns the first time of the schedule after the given one, or zero.
func (t Task) Next(after time.Time) time.Time { return NextTime(t.Schedule, after) }

// NextTime returns the first time of a cron expression after the given one, or zero.
func NextTime(schedule string, after time.Time) time.Time {
	parsed, err := cron.ParseStandard(schedule)
	if schedule == "" || err != nil {
		return time.Time{}
	}
	return parsed.Next(after.Local())
}

// Problem returns what is wrong with the task, or "".
func (t Task) Problem() string {
	switch {
	case t.Timeout <= 0:
		return "the timeout of a task must be positive"
	case t.Schedule == "":
		return ""
	}
	return scheduleProblem(t.Schedule)
}

func scheduleProblem(schedule string) string {
	// An interval has no fixed times, so nobody could say whether a run was missed.
	if _, err := cron.ParseStandard(schedule); err != nil || strings.HasPrefix(schedule, "@every") || strings.Contains(schedule, "TZ=") {
		return "the schedule must be a cron expression with five fields, such as \"30 3 * * *\" for each day at 3:30"
	}
	if NextTime(schedule, time.Now()).IsZero() {
		return "the schedule names a day that does not exist"
	}
	return ""
}

// TaskRun is one run of a task.
type TaskRun struct {
	// WantedAt is the time of the schedule or of the request.
	WantedAt time.Time `json:"wanted_at"`
	// StartedAt is zero for a run that did not start.
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at"`
	// Problem is why the run failed, or "".
	Problem string `json:"problem,omitempty"`
}

// TaskStatus is what the agent reports about the runs of a task.
type TaskStatus struct {
	// NextAt is zero without a schedule.
	NextAt time.Time `json:"next_at,omitzero"`
	// MissedAt is the last time of the schedule without a run, because the node was off or the run before still ran.
	MissedAt time.Time `json:"missed_at,omitzero"`
	// Last is the zero value before the first run ends.
	Last TaskRun `json:"last,omitzero"`
}
