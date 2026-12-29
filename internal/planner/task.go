package planner

import (
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// TaskLateness is how late a run can start. After that, it counts as missed.
const TaskLateness = time.Hour

// TaskRecord is what the agent remembers about the runs of a task.
type TaskRecord struct {
	// CheckedAt is the time up to which the schedule is done. It is zero before the agent saw the task.
	CheckedAt time.Time `json:"checked_at"`
	// WantedAt is set while a run waits or happens.
	WantedAt time.Time `json:"wanted_at,omitzero"`
	// RunID names the container of the run. It is empty until the start.
	RunID string `json:"run_id,omitempty"`
	// Restart is the last request that led to a run.
	Restart  uint64        `json:"restart,omitempty"`
	MissedAt time.Time     `json:"missed_at,omitzero"`
	Last     model.TaskRun `json:"last,omitzero"`
}

// SeenTask ends the run whose container exited, and notes the run that is due.
func (r Record) SeenTask(intent model.Intent, instances []model.Instance, now time.Time) Record {
	if intent.Task == nil {
		return r
	}
	if r.Task.CheckedAt.IsZero() {
		// A task that moved here brings its old requests along.
		r.Task = TaskRecord{CheckedAt: now, Restart: intent.Restart}
	}
	if r.Task.CheckedAt.Sub(now) > TaskLateness {
		r.Task.CheckedAt = now // the clock was wrong before
	}
	if !r.Task.WantedAt.IsZero() && r.Operation == nil {
		r = r.endRun(intent, instances, now)
	}
	return r.wantRun(intent, now)
}

func (r Record) endRun(intent model.Intent, instances []model.Instance, now time.Time) Record {
	run := model.TaskRun{WantedAt: r.Task.WantedAt, FinishedAt: now}
	if r.Task.RunID == "" {
		switch {
		case intent.Desired != model.DesiredRunning:
			r.Task.WantedAt = time.Time{}
		case now.Sub(r.Task.WantedAt) > TaskLateness:
			run.Problem = "it could not start for " + model.Duration(TaskLateness).String()
			r.Task.WantedAt, r.Task.MissedAt, r.Task.Last = time.Time{}, run.WantedAt, run
		}
		return r
	}
	run.Problem = "its container is gone"
	for _, instance := range instances {
		if instance.RuntimeID != r.Task.RunID {
			continue
		}
		if instance.State == model.ObservedCreated || active([]model.Instance{instance}) != nil {
			return r
		}
		run.StartedAt, run.Problem = instance.StartedAt, r.runProblem(intent, instance)
		if !instance.FinishedAt.IsZero() {
			run.FinishedAt = instance.FinishedAt
		}
	}
	r.Task.WantedAt, r.Task.Last = time.Time{}, run
	return r
}

func (r Record) runProblem(intent model.Intent, instance model.Instance) string {
	timeout := time.Duration(intent.Task.Timeout)
	switch {
	case r.StopSent(instance) && r.StopSentAt.Sub(instance.StartedAt) >= timeout:
		return "it ran longer than " + model.Duration(timeout).String()
	case r.StopSent(instance):
		return "somebody stopped it"
	case instance.ExitCode != 0:
		return fmt.Sprintf("it ended with status %d", instance.ExitCode)
	}
	return ""
}

// Due returns the first time of the schedule since the last check, and the first one that is not too late. Both are zero
// when nothing is due.
func Due(schedule string, checkedAt, now time.Time) (first, wanted time.Time) {
	first = model.NextTime(schedule, checkedAt)
	if first.IsZero() || first.After(now) {
		return time.Time{}, time.Time{}
	}
	oldest := now.Add(-TaskLateness)
	if checkedAt.After(oldest) {
		oldest = checkedAt
	}
	if wanted = model.NextTime(schedule, oldest); wanted.After(now) {
		wanted = time.Time{}
	}
	return first, wanted
}

func (r Record) wantRun(intent model.Intent, now time.Time) Record {
	first, wanted := Due(intent.Task.Schedule, r.Task.CheckedAt, now)
	if !first.IsZero() {
		r.Task.CheckedAt = now
		if wanted.IsZero() || !r.Task.WantedAt.IsZero() {
			wanted = time.Time{}
			if intent.Desired == model.DesiredRunning {
				r.Task.MissedAt = first
			}
		}
	}
	if intent.Restart > r.Task.Restart {
		r.Task.Restart = intent.Restart
		if r.Task.WantedAt.IsZero() {
			wanted = now
		}
	}
	if wanted.IsZero() || intent.Desired != model.DesiredRunning {
		return r
	}
	r = r.ResetCounters() // earlier failures say nothing about this run
	r.forgetStop()
	r.Task.WantedAt, r.Task.RunID = wanted, ""
	return r
}

// TaskStatus returns what the agent reports about the runs of a task, or nil.
func (in Input) TaskStatus() *model.TaskStatus {
	if in.Intent.Task == nil {
		return nil
	}
	status := &model.TaskStatus{MissedAt: in.Record.Task.MissedAt, Last: in.Record.Task.Last}
	if in.Intent.Desired == model.DesiredRunning && !in.Record.Task.CheckedAt.IsZero() {
		status.NextAt = in.Intent.Task.Next(in.Record.Task.CheckedAt)
	}
	return status
}

// RestsAsTask reports whether the task needs nothing now, because no run waits or happens.
func (in Input) RestsAsTask() bool {
	return in.Intent.Task != nil && in.Fresh && in.Record.Task.WantedAt.IsZero() && active(in.Instances) == nil
}

// nextTask returns when time alone starts or ends a run.
func (in Input) nextTask() time.Time {
	if running := active(in.Instances); running != nil && !running.StartedAt.IsZero() {
		return running.StartedAt.Add(time.Duration(in.Intent.Task.Timeout))
	}
	return in.Intent.Task.Next(in.Record.Task.CheckedAt)
}

// decideTask gives each run a new container. The last one stays until the next run, so that its logs can be read.
func (in Input) decideTask() Decision {
	if in.Intent.Desired != model.DesiredRunning {
		return in.stopContainers(in.Intent.Desired == model.DesiredRemoved)
	}
	if running := active(in.Instances); running != nil {
		if running.State != model.ObservedRunning {
			return in.stopActive(*running)
		}
		if in.Record.StopSent(*running) || in.Now.Sub(running.StartedAt) >= time.Duration(in.Intent.Task.Timeout) {
			return in.stop(*running)
		}
		return Decision{Action: ActionNone, Converged: true}
	}
	if in.Intent.Container.Image == "" {
		return block(model.ReasonNotDeployed, "nobody deployed this app yet")
	}
	if !in.ImageReady {
		return in.attempt(ActionPull, "") // a wrong name shows up before the first run
	}
	if in.Record.Task.WantedAt.IsZero() {
		return Decision{Action: ActionNone, Converged: true}
	}
	current, _, problem := in.sortInstances()
	if problem != nil {
		return *problem
	}
	if current != nil && current.State == model.ObservedCreated {
		return in.start(ActionStart, current.RuntimeID)
	}
	creation := in.start(ActionCreate, "")
	if creation.Action == ActionCreate && len(in.Instances) > 0 {
		return in.attempt(ActionDelete, in.Instances[0].RuntimeID)
	}
	return creation
}
