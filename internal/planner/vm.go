package planner

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// startWait is the time for a start without a known result. libvirt needs about a second.
const startWait = 30 * time.Second

// decideVM decides the next step for one VM.
func decideVM(in Input) Decision {
	missing := len(in.Instances) == 0 || in.Instances[0].State == model.ObservedMissing
	removed, creates := in.Intent.Desired == model.DesiredRemoved, in.Intent.CreatesVM()
	switch {
	case removed && (missing || !creates):
		return Decision{Action: ActionFinish, Converged: true}
	case missing && creates:
		return in.createVM()
	case missing:
		return block(model.ReasonDomainMissing, "libvirt has no domain with this UUID")
	}
	domain := in.Instances[0]
	if operation := in.Record.Operation; operation != nil {
		return in.resolveVMOperation(*operation, domain)
	}
	if in.DomainProblem != "" {
		return block(model.ReasonDomainUnsafe, in.DomainProblem)
	}
	switch {
	case removed:
		if decision := in.stopVM(domain); !decision.Converged {
			return decision
		}
		return in.attempt(ActionDelete, domain.RuntimeID)
	case in.Intent.Desired == model.DesiredStopped:
		return in.stopVM(domain)
	case creates && domain.Definition != in.Intent.VM.New.Definition():
		return in.redefineVM(domain)
	}
	return in.runVM(domain)
}

// createVM makes the disk and then the domain. libvirt forgot the domain if the disk is there already.
func (in Input) createVM() Decision {
	switch {
	case in.Record.Operation != nil:
		return Decision{Action: ActionClearOperation}
	case in.Intent.Desired == model.DesiredStopped:
		return Decision{Action: ActionNone, Converged: true}
	case !in.ImageReady:
		return in.attempt(ActionPull, "")
	}
	return in.attempt(ActionCreate, in.Intent.Domain())
}

// redefineVM gives a VM its new settings while it is off.
func (in Input) redefineVM(domain model.Instance) Decision {
	switch domain.State {
	case model.ObservedStopped:
		return in.attempt(ActionCreate, domain.RuntimeID)
	case model.ObservedRunning:
		return in.stop(domain)
	}
	return in.runVM(domain)
}

// resolveVMOperation never repeats a start or a stop without a known result, because it may still take effect.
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
	case ActionCreate, ActionDelete:
		return Decision{Action: ActionClearOperation}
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
