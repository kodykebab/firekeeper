package fake

import (
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Crash ends the running container of a workload, as a fault would.
func (c *Containers) Crash(workload string) {
	c.change(workload, model.ObservedRunning, func(target *instance) {
		target.State, target.RawState, target.ExitCode = model.ObservedStopped, "exited", 1
	})
}

// Pause pauses the running container of a workload, as another tool would.
func (c *Containers) Pause(workload string) {
	c.change(workload, model.ObservedRunning, func(target *instance) {
		target.State, target.RawState = model.ObservedPaused, "paused"
	})
}

// Unpause resumes the paused container of a workload.
func (c *Containers) Unpause(workload string) {
	c.change(workload, model.ObservedPaused, func(target *instance) {
		target.State, target.RawState = model.ObservedRunning, "running"
	})
}

// Vanish deletes a stopped container of a workload, as another tool would.
func (c *Containers) Vanish(workload string) {
	c.change(workload, model.ObservedStopped, func(target *instance) { c.drop(target.RuntimeID) })
}

// Add puts a container into the runtime that Firekeeper did not create.
func (c *Containers) Add(container model.Instance) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.instances[container.RuntimeID] = &instance{Instance: container, name: container.RuntimeID, foreign: true}
	c.names[container.RuntimeID] = container.RuntimeID
}

func (c *Containers) change(workload string, from model.ObservedState, apply func(*instance)) {
	c.mutex.Lock()
	for _, target := range c.instances {
		if target.WorkloadID == workload && target.State == from && !target.foreign {
			apply(target)
			break
		}
	}
	c.mutex.Unlock()
	c.signal()
}

// Of returns the containers that Firekeeper made for a workload, the newest generation first.
func (c *Containers) Of(workload string) []model.Instance {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var result []model.Instance
	for _, target := range c.instances {
		if target.WorkloadID == workload && !target.foreign {
			result = append(result, target.Instance)
		}
	}
	slices.SortFunc(result, func(a, b model.Instance) int { return int(b.Generation) - int(a.Generation) })
	return result
}

// Violations returns every broken safety rule.
func (c *Containers) Violations() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return slices.Clone(c.violations)
}

// Calls returns the names of all calls that can change a workload.
func (c *Containers) Calls() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return slices.Clone(c.calls)
}

// Uptime returns how long the running container of a workload has run.
func (c *Containers) Uptime(workload string) time.Duration {
	for _, target := range c.Of(workload) {
		if target.State == model.ObservedRunning {
			return time.Since(target.StartedAt)
		}
	}
	return 0
}

// DropEvents starts or stops the loss of runtime events.
func (c *Containers) DropEvents(drop bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.dropEvents = drop
}

// SetPlan replaces the plan while the runtime is in use.
func (c *Containers) SetPlan(plan func(call string) Outcome) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.Plan = plan
}
