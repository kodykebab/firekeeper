package planner

import (
	"cmp"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// decideContainer decides the next step for one container.
func decideContainer(in Input) Decision {
	if in.Record.Operation != nil {
		// Every container call can be repeated, and the observation is fresh.
		return Decision{Action: ActionClearOperation}
	}
	switch {
	case in.KeepStopped:
		return in.keepStopped()
	case in.Still:
		return in.holdStill()
	case in.Intent.Task != nil:
		return in.decideTask()
	case in.Intent.TakesOver():
		return in.decideExisting()
	}
	current, older, problem := in.sortInstances()
	if problem != nil {
		return *problem
	}
	switch in.Intent.Desired {
	case model.DesiredRunning:
		if in.ReplacedRuns {
			return in.yield()
		}
		return in.runContainer(current, older)
	case model.DesiredStopped:
		return in.stopContainers(false)
	}
	return in.stopContainers(true)
}

// sortInstances finds the container of the current generation and the older ones, the oldest first.
func (in Input) sortInstances() (current *model.Instance, older []model.Instance, problem *Decision) {
	seen := map[uint64]bool{}
	for index, instance := range in.Instances {
		if seen[instance.Generation] {
			decision := block(model.ReasonDuplicate, "two containers have the same generation")
			return nil, nil, &decision
		}
		seen[instance.Generation] = true
		switch {
		case instance.Generation > in.Intent.InstanceGeneration():
			decision := block(model.ReasonNewerGeneration, "a container of a newer generation exists")
			return nil, nil, &decision
		case instance.Generation < in.Intent.InstanceGeneration():
			older = append(older, instance)
		default:
			current = &in.Instances[index]
		}
	}
	slices.SortFunc(older, func(a, b model.Instance) int { return cmp.Compare(a.Generation, b.Generation) })
	return current, older, nil
}

func (in Input) runContainer(current *model.Instance, older []model.Instance) Decision {
	if kept := in.kept(older); kept != nil {
		return in.keepOlder(current, *kept)
	}
	if running := active(older); running != nil && !in.Intent.Exclusive() {
		return in.switchFrom(*running, older, current)
	}
	if current != nil && current.State == model.ObservedRunning {
		return in.keepRunning(*current, older)
	}
	if current != nil && in.Record.froze(*current) {
		return in.sleep(*current)
	}
	if current != nil && in.Record.rests(*current) && !in.InUse {
		return Decision{Action: ActionNone, Converged: true}
	}
	if current != nil {
		if decision, waiting := in.waitForSettledState(*current); waiting {
			return decision
		}
	}
	if current == nil {
		return in.replace(older)
	}
	if running := active(older); running != nil {
		return in.stopActive(*running)
	}
	return in.start(ActionStart, current.RuntimeID)
}

// yield leaves the data to the replaced container. Firekeeper gave it up, so it stops only its own one.
func (in Input) yield() Decision {
	if decision := in.stopContainers(false); decision.Action != ActionNone {
		return decision
	}
	return block(model.ReasonReplacedRuns, "the old container runs again, and both use the same data")
}

// replace stops the old container only when the new one can be created at once.
func (in Input) replace(older []model.Instance) Decision {
	if in.Intent.Container.Image == "" {
		return block(model.ReasonNotDeployed, "nobody deployed this app yet")
	}
	creation := in.start(ActionCreate, "")
	if creation.Action != ActionCreate {
		return creation
	}
	if !in.ImageReady {
		return in.attempt(ActionPull, "")
	}
	if running := active(older); running != nil {
		return in.stopActive(*running)
	}
	return creation
}

func (in Input) keepRunning(current model.Instance, older []model.Instance) Decision {
	if running := active(older); running != nil {
		return in.stopActive(*running)
	}
	if current.RuntimeID == in.Record.RestingID && (!in.InUse || in.Record.StopSent(current)) {
		return in.stop(current)
	}
	wasHealthy := in.Record.HealthyID == current.RuntimeID && in.Record.HealthyStart.Equal(current.StartedAt)
	if in.Intent.RestartOnUnhealthy && in.Health == model.HealthUnhealthy && wasHealthy {
		if !in.canStart() {
			return block(model.ReasonCrashLoop, "the workload is unhealthy and started five times in ten minutes")
		}
		return in.stop(current)
	}
	if len(older) > 0 {
		return in.attempt(ActionDelete, older[0].RuntimeID)
	}
	if in.idle(current) {
		return Decision{Action: ActionFreeze, Target: current.RuntimeID}
	}
	return in.running(current)
}

// idle reports whether the container should freeze now. A failed attempt waits until the counters reset.
func (in Input) idle(current model.Instance) bool {
	starting := in.Intent.Health != nil && in.Health != model.HealthHealthy
	return in.Intent.FreezeAfter > 0 && !in.InUse && !starting && in.Record.Attempts == 0 && !in.Now.Before(in.freezeAt(current))
}

func (in Input) freezeAt(current model.Instance) time.Time {
	last := in.LastUse
	if current.StartedAt.After(last) {
		last = current.StartedAt
	}
	return last.Add(time.Duration(in.Intent.FreezeAfter))
}

// NextChange returns when time alone freezes a running container, stops a frozen one or starts a task, or zero.
func (in Input) NextChange() time.Time {
	current := in.current()
	var at time.Time
	switch {
	case in.Intent.Task != nil:
		at = in.nextTask()
	case in.InUse || current == nil:
	case in.Intent.FreezeAfter > 0 && current.State == model.ObservedRunning:
		at = in.freezeAt(*current)
	case in.Intent.StopAfter > 0 && in.Record.froze(*current):
		at = in.restAt()
	}
	if at.After(in.Now) {
		return at
	}
	return time.Time{}
}

func (in Input) restAt() time.Time { return in.Record.FrozenAt.Add(time.Duration(in.Intent.StopAfter)) }

// RestDue reports whether the container was frozen long enough to stop.
func (in Input) RestDue() bool {
	current := in.current()
	return in.Fresh && in.Intent.StopAfter > 0 && current != nil && in.Record.froze(*current) && !in.Now.Before(in.restAt())
}

// Asleep reports whether the agent froze or stopped the container of this generation, because nobody used it.
func (in Input) Asleep() bool {
	current := in.current()
	return in.Fresh && current != nil && !in.Record.FrozenForBackup && (in.Record.froze(*current) || in.Record.rests(*current))
}

func (in Input) current() *model.Instance {
	for index, instance := range in.Instances {
		if instance.Generation == in.Intent.InstanceGeneration() {
			return &in.Instances[index]
		}
	}
	return nil
}

// sleep keeps a frozen container as it is until somebody needs it, or until it should stop.
func (in Input) sleep(current model.Instance) Decision {
	rest := !in.InUse && !in.DependentUp && in.RestDue()
	switch {
	case in.Record.FrozenForBackup:
		return in.attempt(ActionThaw, current.RuntimeID)
	case !in.InUse && !rest:
		return Decision{Action: ActionNone, Converged: true}
	case in.DependencyAsleep:
		return wait(model.ReasonDependency, "a workload that this one needs still wakes")
	}
	decision := in.attempt(ActionThaw, current.RuntimeID)
	decision.Rest = rest
	return decision
}

// stopContainers stops every container of the workload and can delete them.
func (in Input) stopContainers(remove bool) Decision {
	if running := active(in.Instances); running != nil {
		return in.stopActive(*running)
	}
	if remove && len(in.Instances) > 0 {
		return in.attempt(ActionDelete, in.Instances[0].RuntimeID)
	}
	if remove {
		return Decision{Action: ActionFinish, Converged: true}
	}
	return Decision{Action: ActionNone, Converged: true}
}

// stopActive stops a container that is not at rest.
func (in Input) stopActive(instance model.Instance) Decision {
	if instance.State == model.ObservedRunning || in.Intent.ForceStop {
		return in.stop(instance)
	}
	decision, _ := in.waitForSettledState(instance)
	return decision
}

// waitForSettledState handles the states in which the agent must not act.
func (in Input) waitForSettledState(instance model.Instance) (Decision, bool) {
	switch instance.State {
	case model.ObservedPaused:
		if in.Record.froze(instance) {
			// Podman delivers a stop signal only after the thaw.
			return in.attempt(ActionThaw, instance.RuntimeID), true
		}
		return block(model.ReasonPaused, "another tool paused the container"), true
	case model.ObservedStopping:
		return in.waitForStop(in.StoppingSince), true
	case model.ObservedCreated, model.ObservedStopped, model.ObservedCrashed:
		return Decision{}, false
	}
	return block(model.ReasonUnexpectedState, instance.RawState), true
}

// Active reports whether the container still holds processes.
func Active(instance model.Instance) bool { return active([]model.Instance{instance}) != nil }

// active returns the first instance that still holds processes, or nil.
func active(instances []model.Instance) *model.Instance {
	for index, instance := range instances {
		switch instance.State {
		case model.ObservedCreated, model.ObservedStopped, model.ObservedCrashed, model.ObservedMissing:
		default:
			return &instances[index]
		}
	}
	return nil
}
