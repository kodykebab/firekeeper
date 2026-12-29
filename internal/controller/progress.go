package controller

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// saveInterval limits how old the saved time of an unchanged observation gets.
const saveInterval = 5 * time.Minute

type savedStatus struct {
	status model.WorkloadStatus
	at     time.Time
}

// progress saves changed observations and moves the jobs that they concern.
func (s *agentSession) progress(ctx context.Context, fresh []model.WorkloadStatus) error {
	now := time.Now()
	var changed []model.WorkloadStatus
	for _, status := range fresh {
		saved, known := s.saved[status.WorkloadID]
		if !known || !reflect.DeepEqual(saved.status, status) || now.Sub(saved.at) > saveInterval {
			changed = append(changed, status)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	err := s.store.Write(ctx, actorController, func(tx *store.Tx) error {
		workloads, err := tx.NodeWorkloads(s.node.ID)
		if err != nil {
			return err
		}
		known := map[string]store.Workload{}
		for _, workload := range workloads {
			known[workload.Intent.WorkloadID] = workload
		}
		for _, status := range changed {
			if workload, found := known[status.WorkloadID]; found {
				if err := s.observe(tx, workload, status, now); err != nil {
					return err
				}
			} else if status.Converged {
				if err := tx.ForgetOldCopy(s.node.ID, status.WorkloadID, status.ObservedGeneration); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, status := range changed {
		s.saved[status.WorkloadID] = savedStatus{status, now}
	}
	s.fleet.ring()
	return nil
}

func (s *agentSession) observe(tx *store.Tx, workload store.Workload, status model.WorkloadStatus, now time.Time) error {
	intent := workload.Intent
	if err := tx.SaveObservation(status, now); err != nil {
		return err
	}
	event := store.Event{Node: s.node.Name, Stack: intent.Stack, Workload: intent.Name}
	if status.State == model.ObservedCrashed && workload.Status.Instance.StartedAt != status.Instance.StartedAt {
		event.Kind, event.Severity, event.Message = "workload.crashed", store.SeverityWarning, "the workload exited without a request"
		if err := tx.AddEvent(event); err != nil {
			return err
		}
	}
	if err := addTaskEvents(tx, event, workload.Status.Task, status.Task); err != nil {
		return err
	}
	if err := addCallEvents(tx, event, workload.Status.Calls, status.Calls); err != nil {
		return err
	}
	if status.ObservedGeneration != intent.Generation {
		return nil
	}
	if err := moveJob(tx, event, status); err != nil {
		return err
	}
	if intent.Desired != model.DesiredRemoved || !status.Converged {
		return nil
	}
	// A move and a conversion still need the workload.
	if open, err := hasProcedure(tx, intent.Stack); err != nil || open {
		return err
	}
	return tx.DeleteWorkload(intent)
}

// addTaskEvents notes each run that ended and each time without a run. Before may be nil.
func addTaskEvents(tx *store.Tx, event store.Event, before, now *model.TaskStatus) error {
	if now == nil {
		return nil
	}
	if before == nil {
		before = &model.TaskStatus{}
	}
	if last := now.Last; !last.WantedAt.IsZero() && !last.FinishedAt.Equal(before.Last.FinishedAt) {
		event.Kind, event.Severity, event.Message = "task.succeeded", store.SeverityInfo, "the run is complete"
		if last.Problem != "" {
			event.Kind, event.Severity, event.Message = "task.failed", store.SeverityError, "the run failed: "+last.Problem
		}
		if err := tx.AddEvent(event); err != nil {
			return err
		}
	}
	if now.MissedAt.IsZero() || now.MissedAt.Equal(before.MissedAt) || now.MissedAt.Equal(now.Last.WantedAt) {
		return nil
	}
	event.Kind, event.Severity = "task.missed", store.SeverityWarning
	event.Message = "a run did not happen, because the node was off or the run before was not over"
	return tx.AddEvent(event)
}

// addCallEvents notes when a call begins to fail and when it works again. A call can happen each minute, so the log does not
// get every result.
func addCallEvents(tx *store.Tx, event store.Event, before, now []model.CallStatus) error {
	for _, call := range now {
		var old model.CallStatus
		if index := slices.IndexFunc(before, func(other model.CallStatus) bool { return other.Path == call.Path && other.Schedule == call.Schedule }); index >= 0 {
			old = before[index]
		}
		var events []store.Event
		add := func(kind string, severity store.Severity, message string) {
			event.Kind, event.Severity, event.Message = kind, severity, message
			events = append(events, event)
		}
		switch failed, failedBefore := call.Last.Problem != "", old.Last.Problem != ""; {
		case failed && !failedBefore:
			add("call.failed", store.SeverityError, "the call of "+call.Path+" failed: "+call.Last.Problem)
		case failedBefore && !failed:
			add("call.succeeded", store.SeverityInfo, "the call of "+call.Path+" works again")
		}
		if !call.MissedAt.IsZero() && !call.MissedAt.Equal(old.MissedAt) {
			add("call.missed", store.SeverityWarning, "a call of "+call.Path+" did not happen, because the node was off or the call before was not over")
		}
		for _, event := range events {
			if err := tx.AddEvent(event); err != nil {
				return err
			}
		}
	}
	return nil
}

func moveJob(tx *store.Tx, event store.Event, status model.WorkloadStatus) error {
	jobs, err := tx.Jobs(store.JobFilter{WorkloadID: status.WorkloadID, Unfinished: true})
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Generation != status.ObservedGeneration {
			continue
		}
		state := jobState(status)
		if job.State == state && job.Reason == string(status.Reason) && job.Detail == status.Detail {
			continue
		}
		if err := tx.SetJobState(job.ID, state, string(status.Reason), status.Detail); err != nil {
			return err
		}
		switch state {
		case store.JobSucceeded:
			event.Kind, event.Severity, event.Message = "job.succeeded", store.SeverityInfo, job.Kind+" is complete"
		case store.JobBlocked, store.JobFailed:
			event.Kind, event.Severity, event.Message = "job.blocked", store.SeverityError, job.Kind+" is blocked: "+string(status.Reason)
			if state == store.JobFailed {
				event.Kind, event.Message = "job.failed", job.Kind+" failed: "+status.Detail
			}
		default:
			continue
		}
		if err := tx.AddEvent(event); err != nil {
			return err
		}
	}
	return nil
}

func jobState(status model.WorkloadStatus) store.JobState {
	switch {
	case status.Converged:
		return store.JobSucceeded
	case status.Blocked && (status.Reason == model.ReasonActionFailed || status.Reason == model.ReasonVersionFailed):
		return store.JobFailed
	case status.Blocked:
		return store.JobBlocked
	case status.Action == "WAIT":
		return store.JobWaiting
	}
	return store.JobRunning
}
