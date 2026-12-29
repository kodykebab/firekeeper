package fake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// Outcome says how one call behaves.
type Outcome struct {
	Delay time.Duration
	// Refuse makes the call fail without an effect.
	Refuse bool
	// Unavailable makes a pull fail as during an outage of the registry.
	Unavailable bool
	// LoseReply makes the call fail after its effect.
	LoseReply bool
}

// recorder runs the calls of a fake runtime with planned faults and records broken rules.
type recorder struct {
	mutex      sync.Mutex
	changed    chan struct{}
	inProgress map[string]bool
	// unseen holds the time of a lost reply, until a list after the call shows the state of the workload.
	unseen     map[string]time.Time
	violations []string
	calls      []string
	dropEvents bool

	// Plan chooses the outcome of each call. It runs under the lock.
	Plan  func(call string) Outcome
	hooks map[string]func(call string)
}

var errLost = errors.New("connection lost")

func newRecorder() recorder {
	return recorder{changed: make(chan struct{}, 1), inProgress: map[string]bool{}, unseen: map[string]time.Time{}, hooks: map[string]func(string){}}
}

// Watch implements the runtime interfaces.
func (r *recorder) Watch(ctx context.Context, changed func()) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.changed:
			changed()
		}
	}
}

// call runs one change with its planned outcome.
func (r *recorder) call(ctx context.Context, name, workload string, effect func() error) error {
	outcome := r.outcome(name)
	if err := r.enter(name, workload); err != nil {
		return err
	}
	defer r.leave(workload)
	r.hook("before", name)
	select {
	case <-time.After(outcome.Delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if outcome.Refuse {
		return fmt.Errorf("%w: planned failure", runtime.ErrRefused)
	}
	if outcome.Unavailable {
		return fmt.Errorf("%w: planned outage", runtime.ErrImageUnavailable)
	}
	r.mutex.Lock()
	err := effect()
	if err == nil && outcome.LoseReply {
		r.unseen[workload] = time.Now()
	}
	r.mutex.Unlock()
	r.signal()
	r.hook("after", name)
	if err == nil && outcome.LoseReply {
		return errLost
	}
	return err
}

func (r *recorder) hook(moment, name string) {
	r.mutex.Lock()
	hook := r.hooks[moment]
	r.mutex.Unlock()
	if hook != nil {
		hook(name)
	}
}

func (r *recorder) outcome(name string) Outcome {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.Plan == nil {
		return Outcome{}
	}
	return r.Plan(name)
}

func (r *recorder) enter(name, workload string) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if name != "pull" {
		r.calls = append(r.calls, name)
	}
	if workload == "" {
		return nil
	}
	if r.inProgress[workload] {
		r.violate("%s of %s overlaps another call", name, workload)
	}
	r.inProgress[workload] = true
	return nil
}

func (r *recorder) leave(workload string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	delete(r.inProgress, workload)
}

func (r *recorder) violate(format string, values ...any) {
	r.violations = append(r.violations, fmt.Sprintf(format, values...))
}

func (r *recorder) signal() {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.dropEvents {
		return
	}
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// Violations returns every broken safety rule.
func (r *recorder) Violations() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return slices.Clone(r.violations)
}

// Calls returns the names of all calls that can change a workload.
func (r *recorder) Calls() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return slices.Clone(r.calls)
}

// LoseReplies marks the calls in progress, because the agent dies before it can save their results.
func (r *recorder) LoseReplies() {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for workload := range r.inProgress {
		r.unseen[workload] = time.Now()
	}
}

// DropEvents starts or stops the loss of runtime events.
func (r *recorder) DropEvents(drop bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.dropEvents = drop
}

// SetPlan replaces the plan while the runtime is in use.
func (r *recorder) SetPlan(plan func(call string) Outcome) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.Plan = plan
}

// SetHook runs a function "before" or "after" the effect of each call, without the lock.
func (r *recorder) SetHook(moment string, hook func(call string)) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.hooks[moment] = hook
}
