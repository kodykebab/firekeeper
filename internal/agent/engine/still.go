package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/planner"
)

// stillness is why the engine keeps a workload from its volumes.
type stillness struct {
	// stopped is set for a restore. A backup only freezes.
	stopped bool
	name    string
	// quiet is set once no container writes. It never goes back while the stillness lasts.
	quiet bool
	// broken means that a container could write again, because the host stops.
	broken bool
}

var errNotStill = errors.New("the containers did not stay frozen, because the host stops")

// Freeze keeps the containers of these workloads frozen until release runs, and starts no other one. It returns when
// none of them writes. Release returns an error when one could write in between.
func (e *Engine) Freeze(ctx context.Context, workloadIDs []string) (release func() error, err error) {
	return e.still(ctx, workloadIDs, false)
}

// Stop is Freeze with a normal stop request. The saved intent stays.
func (e *Engine) Stop(ctx context.Context, workloadIDs []string) (release func() error, err error) {
	return e.still(ctx, workloadIDs, true)
}

// KeepStopped is Stop without the wait. It runs before Run, so that an interrupted restore stays safe.
func (e *Engine) KeepStopped(workloadIDs []string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	for _, id := range workloadIDs {
		e.stills[id] = &stillness{stopped: true, name: id}
	}
}

func (e *Engine) still(ctx context.Context, workloadIDs []string, stopped bool) (func() error, error) {
	wanted := map[string]*stillness{}
	e.mutex.Lock()
	for _, id := range workloadIDs {
		wanted[id] = &stillness{stopped: stopped, name: id}
	}
	maps.Copy(e.stills, wanted)
	e.mutex.Unlock()
	release := func() error {
		e.mutex.Lock()
		defer e.mutex.Unlock()
		defer e.Wake()
		broken := false
		for id, still := range wanted {
			broken = broken || still.broken
			if e.stills[id] == still {
				delete(e.stills, id)
			}
		}
		if broken {
			return errNotStill
		}
		return nil
	}
	e.Wake()
	for {
		busy := e.writing(wanted)
		if len(busy) == 0 {
			return release, nil
		}
		select {
		case <-ctx.Done():
			release()
			return nil, errors.New("these workloads can still write to the volumes: " + strings.Join(busy, ", "))
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (e *Engine) writing(wanted map[string]*stillness) []string {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	var names []string
	for _, still := range wanted {
		if !still.quiet {
			names = append(names, still.name)
		}
	}
	slices.Sort(names)
	return names
}

// breakStill notes a thaw before it happens, because the copy could end before the next pass.
func (e *Engine) breakStill(workloadID string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	if still := e.stills[workloadID]; still != nil {
		still.broken = still.quiet
	}
}

// applyStill tells the planner about a backup or a restore, and notes what the containers do.
func (e *Engine) applyStill(input *planner.Input) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	still := e.stills[input.Intent.WorkloadID]
	if still == nil {
		return
	}
	input.Still, input.KeepStopped = !still.stopped, still.stopped
	still.name = input.Intent.Name
	_, busy := e.busy[input.Intent.WorkloadID]
	preparing := input.Record.Preparation != nil && !input.Record.Preparation.Done
	switch quiet := !busy && !preparing && input.Quiet(); {
	case quiet:
		still.quiet = true
	case still.quiet && input.Fresh:
		still.broken = true
	}
}
