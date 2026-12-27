package planner

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// startWait is the time for a start without a known result. libvirt needs about a second.
const startWait = 30 * time.Second

// decideVM implements the table of section 8.2 of the spec.
func decideVM(in Input) Decision {
	if in.Intent.Desired == model.DesiredRemoved {
		return Decision{Action: ActionFinish, Converged: true}
	}
	if len(in.Instances) == 0 || in.Instances[0].State == model.ObservedMissing {
		return block(model.ReasonDomainMissing, "libvirt has no domain with this UUID")
	}
	domain := in.Instances[0]
	if operation := in.Record.Operation; operation != nil {
		return in.resolveVMOperation(*operation, domain)
	}
	if in.DomainProblem != "" {
		return block(model.ReasonDomainUnsafe, in.DomainProblem)
	}
	if in.Intent.Desired == model.DesiredRunning {
		return in.runVM(domain)
	}
	return in.stopVM(domain)
}

// resolveVMOperation never repeats a call without a known result, because it may still take effect.
func (in Input) resolveVMOperation(operation Operation, domain model.Instance) Decision {
	reached, reason, deadline := false, model.ReasonOperationUnknown, time.Time{}
	switch operation.Action {
	case ActionStart:
		reached = domain.State == model.ObservedRunning
		if starts := in.Record.Starts; len(starts) > 0 {
			deadline = starts[len(starts)-1].Add(startWait)
		}
	case ActionStop:
		reached = domain.State == model.ObservedStopped
		reason, deadline = model.ReasonStopping, in.Record.StopSentAt.Add(time.Duration(in.Intent.StopTimeout))
	case ActionKill:
		reached = domain.State == model.ObservedStopped
	}
	if reached || in.Intent.ResolveOperation == operation.ID {
		return Decision{Action: ActionClearOperation, Reached: reached}
	}
	if in.Now.Before(deadline) {
		return wait(reason, "")
	}
	return block(model.ReasonOperationUnknown, "check the VM, then resolve operation "+operation.ID)
}

func (in Input) runVM(domain model.Instance) Decision {
	restart := in.Intent.Restart > in.Record.CompletedRestart
	switch domain.State {
	case model.ObservedRunning:
		if restart {
			return in.stop(domain)
		}
		return in.running(domain)
	case model.ObservedStopped:
		return in.start(ActionStart, domain.RuntimeID)
	case model.ObservedStopping:
		return in.waitForStop(in.StoppingSince)
	case model.ObservedCrashed:
		return Decision{Action: ActionObserve, Reason: model.ReasonDomainCrashed, Detail: "the domain is still active"}
	case model.ObservedPaused:
		return block(model.ReasonPaused, domain.Reason)
	}
	return block(model.ReasonUnexpectedState, domain.RawState)
}

func (in Input) stopVM(domain model.Instance) Decision {
	switch domain.State {
	case model.ObservedStopped:
		return Decision{Action: ActionNone, Converged: true}
	case model.ObservedRunning:
		return in.stop(domain)
	}
	if in.Intent.ForceStop {
		return in.stop(domain)
	}
	switch domain.State {
	case model.ObservedStopping:
		return in.waitForStop(in.StoppingSince)
	case model.ObservedPaused:
		return block(model.ReasonPaused, domain.Reason)
	case model.ObservedCrashed:
		return block(model.ReasonDomainCrashed, domain.Reason)
	}
	return block(model.ReasonUnexpectedState, domain.RawState)
}
