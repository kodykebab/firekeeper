// Package engine makes the workloads of one node match their saved intent.
package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	sweepInterval  = 30 * time.Second
	listTimeout    = 10 * time.Second
	changeTimeout  = 60 * time.Second
	pullTimeout    = 30 * time.Minute
	maximumChanges = 4
	maximumPulls   = 2
)

// Engine reconciles the workloads. Run owns all fields without a lock.
type Engine struct {
	store      *store.Store
	containers runtime.Containers
	vms        runtime.VMs
	log        *slog.Logger
	// checkVolume returns why a volume is not ready, or "".
	checkVolume func(model.Volume) string

	wake    chan struct{}
	results chan result
	workers sync.WaitGroup

	authority     string
	busy          map[string]planner.Action
	stoppingSince map[string]time.Time
	monitors      map[string]*monitor
	// baseTurn is full while a worker creates or deletes images that disks share.
	baseTurn chan struct{}

	mutex        sync.Mutex
	preparations map[string]preparation
	statuses     map[string]model.WorkloadStatus
	problem      model.Reason
	// paused is set while the host goes to sleep or stops. pauses counts its changes.
	paused model.Reason
	pauses int
	// uses counts the open connections of each workload. lastUse is the last time that somebody needed it.
	uses    map[string]int
	lastUse map[string]time.Time
	// naps holds the workloads that sleep now. wakes is the list of the last wakes.
	naps map[string]*nap
	// stills holds the workloads that a backup or a restore keeps from their volumes.
	stills  map[string]*stillness
	wakes   []Wake
	changed func()
	removed func()
}

// Options are the parts that an engine works with.
type Options struct {
	Store      *store.Store
	Containers runtime.Containers
	// VMs is nil on a host without libvirt.
	VMs         runtime.VMs
	Log         *slog.Logger
	CheckVolume func(model.Volume) string
	// Changed runs after each pass. It must not block.
	Changed func()
	// Removed runs after the end of a removal. It must not block.
	Removed func()
}

// New returns an engine that does nothing until Run.
func New(options Options) *Engine {
	return &Engine{
		store: options.Store, containers: options.Containers, vms: options.VMs, log: options.Log,
		checkVolume: options.CheckVolume, changed: options.Changed, removed: options.Removed,
		wake: make(chan struct{}, 1), results: make(chan result, maximumChanges+maximumPulls),
		preparations: map[string]preparation{}, busy: map[string]planner.Action{}, stoppingSince: map[string]time.Time{}, monitors: map[string]*monitor{}, baseTurn: make(chan struct{}, 1), statuses: map[string]model.WorkloadStatus{},
		uses: map[string]int{}, lastUse: map[string]time.Time{}, naps: map[string]*nap{}, stills: map[string]*stillness{},
	}
}

// Wake asks for a pass soon. It never blocks.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Statuses returns the result of the last pass. The reason is set when the node cannot work.
func (e *Engine) Statuses() (map[string]model.WorkloadStatus, model.Reason) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	copied := make(map[string]model.WorkloadStatus, len(e.statuses))
	for id, status := range e.statuses {
		copied[id] = status
	}
	return copied, e.problem
}

// cleanSecrets runs once at the start, because a crash or a user can end a container without its files.
func (e *Engine) cleanSecrets(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	if err := e.containers.CleanSecrets(ctx); err != nil && !errors.Is(err, context.Canceled) {
		e.log.Warn("cannot delete the secret files of old containers", "error", err)
	}
}

// Run reconciles until the context ends. It then waits for the calls in progress.
func (e *Engine) Run(ctx context.Context) error {
	authority, err := e.store.Authority(ctx)
	if err != nil {
		return err
	}
	e.authority = authority.ID
	defer e.drain()
	e.cleanSecrets(ctx)
	e.workers.Go(func() { e.watch(ctx, e.containers.Watch) })
	if e.vms != nil {
		e.workers.Go(func() { e.watch(ctx, e.vms.Watch) })
		e.cleanBases(ctx)
	}
	for {
		next := e.pass(ctx)
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		case <-e.wake:
		case finished := <-e.results:
			e.finish(ctx, finished)
		}
		timer.Stop()
	}
}

// drain waits for the calls in progress and saves their results.
func (e *Engine) drain() {
	done := make(chan struct{})
	go func() {
		e.workers.Wait()
		close(done)
	}()
	for {
		select {
		case finished := <-e.results:
			e.finish(context.Background(), finished)
		case <-done:
			for len(e.results) > 0 {
				e.finish(context.Background(), <-e.results)
			}
			return
		}
	}
}

// watch turns runtime events into passes. The sweep covers events that get lost.
func (e *Engine) watch(ctx context.Context, events func(context.Context, func()) error) {
	for ctx.Err() == nil {
		if err := events(ctx, e.Wake); err != nil && ctx.Err() == nil {
			e.log.Warn("the event stream ended", "error", err)
		}
		e.Wake()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}
