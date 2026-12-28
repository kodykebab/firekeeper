package planner

import "github.com/kodykebab/firekeeper/internal/model"

// decideExisting decides the next step for a container that another tool created.
func (in Input) decideExisting() Decision {
	if in.Intent.Desired == model.DesiredRemoved {
		return in.giveBack()
	}
	if len(in.Instances) == 0 {
		return block(model.ReasonContainerMissing, "the container does not exist any more. If another tool created it again, remove this workload and take over the new container")
	}
	current, original := in.Instances[0], in.Intent.Container.Existing.RestartPolicy
	switch {
	case current.Problem != "":
		return block(model.ReasonContainerUnsafe, current.Problem)
	case current.RestartPolicy != model.RestartNever && current.RestartPolicy != original:
		return block(model.ReasonContainerUnsafe, "the restart policy is "+current.RestartPolicy+", and the manifest says "+original)
	case current.RestartPolicy != model.RestartNever:
		return in.attempt(ActionSetRestart, current.RuntimeID)
	case in.Intent.Desired == model.DesiredStopped:
		return in.stopContainers(false)
	case current.State == model.ObservedRunning && in.Intent.Restart > in.Record.CompletedRestart:
		return in.stop(current)
	}
	return in.runContainer(&current, nil)
}

// giveBack restores the restart policy and leaves the container as it is.
func (in Input) giveBack() Decision {
	finish := Decision{Action: ActionFinish, Converged: true}
	if len(in.Instances) == 0 {
		return finish
	}
	current := in.Instances[0]
	switch {
	case in.Record.froze(current):
		return in.attempt(ActionThaw, current.RuntimeID)
	case current.RestartPolicy == model.RestartNever && in.Intent.RestartPolicy() != model.RestartNever:
		return in.attempt(ActionSetRestart, current.RuntimeID)
	}
	return finish
}
