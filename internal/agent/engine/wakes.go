package engine

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/planner"
)

// wakesKept bounds what the agent remembers while the controller is away.
const wakesKept = 2_000

// Wake is one end of a sleep because somebody needed the workload.
type Wake struct {
	ID         string
	WorkloadID string
	At         time.Time
	// Took is the time until the connection was open, or until the workload ran when no connection asked for it.
	Took time.Duration
}

// nap is one sleep of a workload.
type nap struct {
	neededAt time.Time
	// noted means that the wake after this nap is in the list. Many connections can wait for the same one.
	noted bool
}

// Asleep reports whether the workload is frozen or stopped because nobody uses it.
func (e *Engine) Asleep(workloadID string) bool { return e.nap(workloadID) != nil }

// Wakes returns the wakes after a time, the oldest first.
func (e *Engine) Wakes(after time.Time) []Wake {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	return slices.DeleteFunc(slices.Clone(e.wakes), func(wake Wake) bool { return !wake.At.After(after) })
}

func (e *Engine) nap(workloadID string) *nap {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	return e.naps[workloadID]
}

// trackSleep follows the sleep of a workload from pass to pass. Awaited means that somebody needs it now.
func (e *Engine) trackSleep(input planner.Input, awaited, running bool) {
	if !input.Fresh {
		return
	}
	id := input.Intent.WorkloadID
	e.mutex.Lock()
	defer e.mutex.Unlock()
	current := e.naps[id]
	if input.Asleep() {
		if current == nil {
			current = &nap{}
			e.naps[id] = current
		}
		if !awaited {
			current.neededAt = time.Time{}
		} else if current.neededAt.IsZero() {
			current.neededAt = input.Now
		}
		return
	}
	delete(e.naps, id)
	// An open connection notes the wake itself, when the workload answers.
	if current != nil && running && !current.neededAt.IsZero() && e.uses[id] == 0 {
		e.note(id, current, current.neededAt)
	}
}

// woke notes that a connection opened after the nap. The nap is nil when the workload was awake.
func (e *Engine) woke(workloadID string, after *nap, since time.Time) {
	if after == nil {
		return
	}
	e.mutex.Lock()
	defer e.mutex.Unlock()
	e.note(workloadID, after, since)
}

// note needs the lock.
func (e *Engine) note(workloadID string, after *nap, since time.Time) {
	if after.noted {
		return
	}
	after.noted = true
	now := time.Now()
	e.wakes = append(e.wakes, Wake{ID: uuid.NewString(), WorkloadID: workloadID, At: now, Took: now.Sub(since)})
	if extra := len(e.wakes) - wakesKept; extra > 0 {
		e.wakes = slices.Clone(e.wakes[extra:])
	}
}
