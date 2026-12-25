package engine

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// maximumObservationAge bounds the age of what a change is based on. It also covers a host
// that slept without a signal.
const maximumObservationAge = 15 * time.Second

// Pause stops new changes until Resume. A call in progress continues.
func (e *Engine) Pause(reason model.Reason) { e.setPause(reason) }

// Resume allows changes again. The next change needs a scan that starts after this call.
func (e *Engine) Resume() { e.setPause(model.ReasonNone) }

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
