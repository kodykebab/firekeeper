package planner

import (
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// SwitchTimeout is how long a new version may take to become healthy.
	SwitchTimeout = 2 * time.Minute
	// SwitchUptime is how long a new version without a health check must run.
	SwitchUptime = 5 * time.Second
)

// switchFrom starts the new container next to the old one, and stops the old one when the new one works.
func (in Input) switchFrom(old model.Instance, older []model.Instance, current *model.Instance) Decision {
	// The oldest one serves. A later one was still unproven when this generation replaced it.
	unproven := active(slices.DeleteFunc(slices.Clone(older), func(instance model.Instance) bool { return instance.RuntimeID == old.RuntimeID }))
	switch {
	case unproven != nil:
		return in.stopActive(*unproven)
	case in.Record.StopSentTo == old.RuntimeID:
		return in.stopActive(old) // the new one worked already
	case current == nil && !in.ImageReady:
		return in.start(ActionPull, "")
	case old.State != model.ObservedRunning:
		return in.stopActive(old) // this wakes a frozen one, so it can answer until the switch
	case current == nil:
		return in.start(ActionCreate, "")
	}
	switch current.State {
	case model.ObservedCreated:
		return in.start(ActionStart, current.RuntimeID)
	case model.ObservedStopped, model.ObservedCrashed:
		return reject(old, fmt.Sprintf("the new version ended with exit code %d", current.ExitCode))
	case model.ObservedRunning:
	default:
		decision, _ := in.waitForSettledState(*current)
		return decision
	}
	age := in.Now.Sub(current.StartedAt)
	switch {
	case in.Health == model.HealthHealthy, in.Intent.Health == nil && age >= SwitchUptime:
		return in.stopActive(old)
	case age >= SwitchTimeout:
		return reject(old, fmt.Sprintf("the new version was not healthy after %s", model.Duration(SwitchTimeout)))
	}
	return wait(model.ReasonSwitching, "the old version runs until the new one is healthy")
}

func reject(old model.Instance, detail string) Decision {
	return Decision{Action: ActionReject, Target: old.RuntimeID, Detail: detail}
}

// NextSwitch returns when time alone changes the decision about a new version.
func (in Input) NextSwitch() time.Time {
	current := in.current()
	if current == nil {
		return in.Now
	}
	if in.Intent.Health == nil {
		return current.StartedAt.Add(SwitchUptime)
	}
	return current.StartedAt.Add(SwitchTimeout)
}

// kept returns the older container that stays after its successor failed, or nil.
func (in Input) kept(older []model.Instance) *model.Instance {
	if in.Record.Rejection == nil {
		return nil
	}
	index := slices.IndexFunc(older, func(instance model.Instance) bool { return instance.RuntimeID == in.Record.Rejection.KeptID })
	if index < 0 {
		return nil
	}
	return &older[index]
}

// keepOlder stops the failed container and keeps the older one running, also after a crash or a boot.
// The failed container stays for its log.
func (in Input) keepOlder(failed *model.Instance, kept model.Instance) Decision {
	if failed != nil && active([]model.Instance{*failed}) != nil {
		return in.stopActive(*failed)
	}
	if kept.State == model.ObservedRunning {
		return block(model.ReasonVersionFailed, in.Record.Rejection.Detail+". The old version still runs")
	}
	if decision, waiting := in.waitForSettledState(kept); waiting {
		return decision
	}
	return in.start(ActionStart, kept.RuntimeID)
}

// Serving returns the container that new connections should use, or the newest one when none runs.
func (in Input) Serving(decision Decision) *model.Instance {
	var serving *model.Instance
	rank := func(instance model.Instance) int {
		stopping := instance.RuntimeID == in.Record.StopSentTo || decision.Action == ActionStop && instance.RuntimeID == decision.Target
		switch {
		case instance.State != model.ObservedRunning:
			return 0
		case stopping:
			return 1
		}
		return 2
	}
	for index, instance := range in.Instances {
		if serving == nil || rank(instance) > rank(*serving) ||
			rank(instance) == rank(*serving) && (instance.Generation < serving.Generation) == (rank(instance) == 2) {
			serving = &in.Instances[index]
		}
	}
	return serving
}
