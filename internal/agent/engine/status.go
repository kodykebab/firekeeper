package engine

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

func status(input planner.Input, decision planner.Decision, at time.Time) model.WorkloadStatus {
	result := model.WorkloadStatus{
		WorkloadID: input.Intent.WorkloadID, AcceptedGeneration: input.Intent.Generation,
		State: model.ObservedUnknown, Health: input.Health, Converged: decision.Converged,
		Action: string(decision.Action), Blocked: decision.Action == planner.ActionBlock,
		Reason: decision.Reason, Detail: decision.Detail, SampledAt: at,
	}
	result.Task = input.TaskStatus()
	if input.Record.Operation != nil {
		result.Operation = input.Record.Operation.ID
	}
	if !input.Fresh {
		return result
	}
	result.ObservedGeneration = input.Intent.Generation
	result.State = model.ObservedMissing
	if instance := input.Serving(decision); instance != nil {
		result.State, result.Instance = instance.State, *instance
	}
	if instance := &result.Instance; result.State == model.ObservedRunning && !result.Blocked {
		result.Stopping = input.Record.StopSent(*instance) || decision.Action == planner.ActionStop && decision.Target == instance.RuntimeID
	}
	if input.Record.Rejection != nil {
		for _, instance := range input.Instances {
			if instance.Generation == input.Intent.InstanceGeneration() {
				result.FailedID = instance.RuntimeID
			}
		}
	}
	// An exit that nobody requested is a crash, also with exit code 0.
	exited := result.State == model.ObservedStopped && result.Instance.Generation == input.Intent.InstanceGeneration()
	if exited && input.Intent.Task == nil && !input.Intent.IsVM() && input.Intent.Desired == model.DesiredRunning && !input.Asleep() && input.Record.StopSentTo != result.Instance.RuntimeID {
		result.State = model.ObservedCrashed
	}
	return result
}

func finishedStatus(intent model.Intent, at time.Time) model.WorkloadStatus {
	return model.WorkloadStatus{
		WorkloadID: intent.WorkloadID, AcceptedGeneration: intent.Generation, ObservedGeneration: intent.Generation,
		State: model.ObservedMissing, Converged: true, Action: string(planner.ActionNone), SampledAt: at,
	}
}
