// Package planner decides the next step for one workload. It does no I/O and reads no clock.
package planner

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Limits for retries and crashes.
const (
	MaximumStarts   = 5
	CrashWindow     = 10 * time.Minute
	MaximumAttempts = 5
	MaximumDelay    = 30 * time.Second
	// maximumDownloadDelay is longer, because a download has no last attempt.
	maximumDownloadDelay = 5 * time.Minute
)

// ShutdownInterval is the pause between two shutdown requests to one VM.
const ShutdownInterval = 10 * time.Second

// Action is the next step for a workload.
type Action string

const (
	ActionNone           Action = "NONE"
	ActionObserve        Action = "OBSERVE"
	ActionWait           Action = "WAIT"
	ActionBlock          Action = "BLOCK"
	ActionPull           Action = "PULL"
	ActionCreate         Action = "CREATE"
	ActionStart          Action = "START"
	ActionStop           Action = "STOP"
	ActionKill           Action = "KILL"
	ActionDelete         Action = "DELETE"
	ActionFreeze         Action = "FREEZE"
	ActionThaw           Action = "THAW"
	ActionSetRestart     Action = "SET_RESTART_POLICY" // of an existing container
	ActionReject         Action = "REJECT"             // the new version failed, so the old container stays
	ActionClearOperation Action = "CLEAR_OPERATION"
	ActionFinish         Action = "FINISH" // the removal is complete, or the workload is no longer managed
)

// Changes reports whether the action changes a workload in the runtime.
func (a Action) Changes() bool {
	switch a {
	case ActionCreate, ActionStart, ActionStop, ActionKill, ActionDelete, ActionFreeze, ActionThaw, ActionSetRestart:
		return true
	}
	return false
}

// Decision is one action with its target and its explanation.
type Decision struct {
	Action Action
	// Target is the runtime ID that the action applies to.
	Target string
	Reason model.Reason
	Detail string
	// Converged means that the fresh observation matches the intent.
	Converged bool
	// ResetCounters means that the workload ran long enough to clear its limits.
	ResetCounters bool
	// Repeat means that the stop request continues an earlier one, whose deadline stays.
	Repeat bool
	// Rest means that the container stops after this thaw, because nobody uses it.
	Rest bool
	// ForBackup means that this freeze ends with the backup, also when nobody uses the workload.
	ForBackup bool
	// Reached means that a cleared operation had its effect.
	Reached bool
}

// Input is everything that a decision depends on.
type Input struct {
	Now    time.Time
	Intent model.Intent
	Record Record

	// Hold is set while a maintenance or recovery hold is active.
	Hold model.Reason
	// Fresh means that Instances is a complete and current answer of the runtime.
	Fresh     bool
	Instances []model.Instance
	// StoppingSince is the time when the agent first saw the state STOPPING.
	StoppingSince time.Time
	Health        model.Health

	ImageReady bool
	// VolumeProblem and DependencyProblem block a start while they are not empty.
	VolumeProblem     string
	DependencyProblem string
	// DependentsRunning means that workloads that need this one must stop first.
	DependentsRunning bool
	// InUse means that a person or an awake workload needs this one now. LastUse is the last time of that.
	InUse   bool
	LastUse time.Time
	// DependentUp means that a workload that needs this one is not stopped. A stop would end its connections.
	DependentUp bool
	// DependencyAsleep means that a workload that this one needs must wake first.
	DependencyAsleep bool
	// Still means that a backup copies the volumes, and KeepStopped that a restore changes them.
	Still       bool
	KeepStopped bool
	// ReplacedRuns means that somebody started the container whose place this one took.
	ReplacedRuns bool
	// DomainProblem is the result of the checks before the first change of a VM.
	DomainProblem string
}

// Decide returns the next step. A hold turns every step into a wait, but not the view of the state.
func Decide(in Input) Decision {
	decision := decide(in)
	// A frozen container cannot react to the stop signal of the host, and the host would kill it. The end of a
	// backup must not wait for the end of a hold or for a new version. A forced stop needs no thaw.
	endsBackup := in.Record.FrozenForBackup && !in.Still && (in.Hold != model.ReasonNone || !in.Intent.ForceStop)
	mustThaw := in.Hold == model.ReasonHostStopping || endsBackup
	if mustThaw && in.Fresh && in.Record.Operation == nil {
		for _, instance := range in.Instances {
			if in.Record.froze(instance) {
				return in.attempt(ActionThaw, instance.RuntimeID)
			}
		}
	}
	if in.Hold == model.ReasonNone || decision.Action == ActionNone || decision.Action == ActionObserve {
		return decision
	}
	return Decision{Action: ActionWait, Reason: in.Hold}
}

func decide(in Input) Decision {
	if !in.Fresh {
		return Decision{Action: ActionObserve, Reason: model.ReasonNotObserved}
	}
	if in.Intent.IsVM() {
		return decideVM(in)
	}
	return decideContainer(in)
}

// canStart reports whether another start stays within the crash limit.
func (in Input) canStart() bool {
	return !in.Record.CrashLoop && len(recentStarts(in.Record.Starts, in.Now)) < MaximumStarts
}

// start returns ActionStart, or the reason why a start must not happen now.
func (in Input) start(action Action, target string) Decision {
	switch {
	case !in.canStart():
		return block(model.ReasonCrashLoop, "the workload started five times in ten minutes")
	case in.VolumeProblem != "":
		return wait(model.ReasonVolumeNotReady, in.VolumeProblem)
	case in.DependencyProblem != "":
		return wait(model.ReasonDependency, in.DependencyProblem)
	}
	return in.attempt(action, target)
}

// attempt returns the action, unless earlier failures forbid it.
func (in Input) attempt(action Action, target string) Decision {
	// The container was awake before the backup, so its thaw never gives up.
	endsBackup := action == ActionThaw && in.Record.FrozenForBackup
	if in.Record.Attempts >= MaximumAttempts && !endsBackup {
		return block(model.ReasonActionFailed, in.Record.LastError)
	}
	if in.Now.Before(in.Record.NextAttempt) {
		if action == ActionPull && in.Record.Outages >= MaximumAttempts {
			return wait(model.ReasonImageUnavailable, in.Record.LastError)
		}
		return wait(model.ReasonRetryLater, in.Record.LastError)
	}
	return Decision{Action: action, Target: target}
}

// stop sends one stop request, then waits for its effect. A VM gets the request again until the deadline.
func (in Input) stop(instance model.Instance) Decision {
	if in.Intent.ForceStop {
		return in.attempt(ActionKill, instance.RuntimeID)
	}
	if in.DependentsRunning {
		return wait(model.ReasonDependency, "workloads that need this one are still running")
	}
	// A start after the signal begins a new run, which needs its own signal.
	if !in.Record.StopSent(instance) {
		return in.attempt(ActionStop, instance.RuntimeID)
	}
	decision := in.waitForStop(in.Record.StopSentAt)
	// A guest that still starts loses the request. A container cannot lose its signal.
	if in.Intent.IsVM() && decision.Action == ActionWait && !in.Now.Before(in.Record.nextShutdown()) {
		return Decision{Action: ActionStop, Target: instance.RuntimeID, Repeat: true}
	}
	return decision
}

// NextStop returns when time alone changes the decision about a sent stop request.
func (in Input) NextStop() time.Time {
	deadline, next := in.Record.StopSentAt.Add(time.Duration(in.Intent.StopTimeout)), in.Record.nextShutdown()
	if in.Intent.IsVM() && next.After(in.Now) && next.Before(deadline) {
		return next
	}
	return deadline
}

func (in Input) waitForStop(since time.Time) Decision {
	if !since.IsZero() && in.Now.Sub(since) >= time.Duration(in.Intent.StopTimeout) {
		return block(model.ReasonStopTimeout, "the workload did not stop in time")
	}
	return wait(model.ReasonStopping, "")
}

// running returns the decision for an instance that already matches the intent.
func (in Input) running(instance model.Instance) Decision {
	longRun := !instance.StartedAt.IsZero() && in.Now.Sub(instance.StartedAt) >= CrashWindow && in.Health != model.HealthUnhealthy
	return Decision{Action: ActionNone, Converged: true, ResetCounters: longRun && in.Record.hasFailures()}
}

func wait(reason model.Reason, detail string) Decision {
	return Decision{Action: ActionWait, Reason: reason, Detail: detail}
}

func block(reason model.Reason, detail string) Decision {
	return Decision{Action: ActionBlock, Reason: reason, Detail: detail}
}
