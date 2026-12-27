package engine

import (
	"context"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// maximumObservationAge bounds the age of what a change is based on. It also covers a host
// that slept without a signal.
const maximumObservationAge = 15 * time.Second

// Pause stops new changes until Resume. A call in progress continues.
func (e *Engine) Pause(reason model.Reason) { e.setPause(reason) }

// Resume allows changes again. The next change needs a scan that starts after this call.
func (e *Engine) Resume() { e.setPause(model.ReasonNone) }

// PrepareForStop stops new changes and waits until no container is frozen.
func (e *Engine) PrepareForStop(ctx context.Context) {
	e.Pause(model.ReasonHostStopping)
	for ctx.Err() == nil {
		workloads, err := e.store.Workloads(ctx)
		frozen := func(workload store.Workload) bool { return workload.Record.FrozenID != "" }
		if err != nil || !slices.ContainsFunc(workloads, frozen) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (e *Engine) setPause(reason model.Reason) {
	e.mutex.Lock()
	e.paused = reason
	e.pauses++
	e.mutex.Unlock()
	e.Wake()
}

func (e *Engine) pause() (reason model.Reason, count int) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	return e.paused, e.pauses
}

// outdated reports whether the host slept or stops since the scan started.
func (e *Engine) outdated(seen observation) bool {
	_, count := e.pause()
	return count != seen.pauses || model.Age(seen.at) > maximumObservationAge
}
