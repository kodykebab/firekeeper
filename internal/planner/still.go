package planner

import "github.com/kodykebab/firekeeper/internal/model"

// holdStill freezes what runs and starts nothing, because a backup copies the volumes.
func (in Input) holdStill() Decision {
	for _, instance := range in.Instances {
		switch {
		case active([]model.Instance{instance}) == nil, in.Record.froze(instance):
		case instance.State == model.ObservedRunning && in.Record.StopSent(instance):
			return in.waitForStop(in.Record.StopSentAt)
		case instance.State == model.ObservedRunning:
			decision := in.attempt(ActionFreeze, instance.RuntimeID)
			decision.ForBackup = decision.Action == ActionFreeze
			return decision
		default:
			decision, _ := in.waitForSettledState(instance)
			return decision
		}
	}
	return wait(model.ReasonBackup, "")
}

// keepStopped stops everything and starts nothing, because a restore changes the volumes.
func (in Input) keepStopped() Decision {
	if decision := in.stopContainers(false); decision.Action != ActionNone {
		return decision
	}
	decision := wait(model.ReasonRestore, "")
	// The app starts with other data, so its earlier failures prove nothing.
	decision.ResetCounters = len(in.Record.Starts) > 0 || in.Record.Attempts > 0 || in.Record.CrashLoop
	return decision
}

// Quiet reports whether the volumes are safe for the backup or the restore that this input names.
func (in Input) Quiet() bool {
	if !in.Fresh || in.Record.Operation != nil {
		return false
	}
	for _, instance := range in.Instances {
		if active([]model.Instance{instance}) != nil && (in.KeepStopped || !in.Record.froze(instance)) {
			return false
		}
	}
	return true
}
