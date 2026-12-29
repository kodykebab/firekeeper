package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	startPoll = 100 * time.Millisecond
	// startPeriod is how long after its start a workload may still open its port.
	startPeriod = 30 * time.Second
	// healthyTimeout covers a database that repairs itself after a power loss.
	healthyTimeout = 5 * time.Minute
)

// Dial connects to a TCP port of a workload and wakes it first when it is asleep. While the workload starts, it tries
// again until the context ends. It never reaches the host or another machine.
func (e *Engine) Dial(ctx context.Context, workloadID string, port uint16) (net.Conn, error) {
	return e.dial(ctx, workloadID, func(model.Intent) (uint16, error) { return port, nil })
}

// DialRoute is Dial for the port of the route.
func (e *Engine) DialRoute(ctx context.Context, workloadID string) (net.Conn, error) {
	portOf := func(intent model.Intent) (uint16, error) {
		if intent.Route == nil {
			return 0, errors.New("this workload has no route")
		}
		return intent.Route.Port, nil
	}
	intent, err := e.intent(ctx, workloadID)
	if err == nil {
		_, err = portOf(intent) // without a route, nothing wakes
	}
	if err != nil {
		return nil, err
	}
	return e.dial(ctx, workloadID, portOf)
}

// Awake wakes a container and returns its ID. The container stays awake until done runs.
func (e *Engine) Awake(ctx context.Context, workloadID string) (containerID string, done func(), err error) {
	done, err = e.reach(ctx, workloadID, func(intent model.Intent) error {
		if intent.IsVM() {
			return errors.New("the workload is a VM")
		}
		status, err := e.awake(ctx, workloadID, time.Time{})
		containerID = status.Instance.RuntimeID
		return err
	})
	return containerID, done, err
}

// AwaitHealthy waits until the health check of an awake workload succeeds. Without a check there is nothing to wait for.
func (e *Engine) AwaitHealthy(ctx context.Context, workloadID string) error {
	ctx, cancel := context.WithTimeout(ctx, healthyTimeout)
	defer cancel()
	for {
		intent, err := e.intent(ctx, workloadID)
		if err != nil {
			return err
		}
		if statuses, _ := e.Statuses(); intent.Health == nil || statuses[workloadID].Health == model.HealthHealthy {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the workload is not healthy after %s", model.Duration(healthyTimeout))
		case <-time.After(startPoll):
		}
	}
}

func (e *Engine) dial(ctx context.Context, workloadID string, portOf func(model.Intent) (uint16, error)) (net.Conn, error) {
	var opened net.Conn
	done, err := e.reach(ctx, workloadID, func(intent model.Intent) error {
		port, err := portOf(intent)
		if err == nil {
			opened, err = e.dialServing(ctx, intent, port)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &usedConnection{opened, done}, nil
}

// reach counts as use of the workload until done runs. It repeats the attempt while the workload starts.
func (e *Engine) reach(ctx context.Context, workloadID string, attempt func(model.Intent) error) (done func(), err error) {
	if _, err := e.intent(ctx, workloadID); err != nil {
		return nil, err
	}
	since, sleeping := time.Now(), e.nap(workloadID)
	done = e.use(workloadID)
	for {
		intent, err := e.intent(ctx, workloadID)
		if err == nil {
			err = attempt(intent)
		}
		if err == nil {
			e.woke(workloadID, sleeping, since)
			return done, nil
		}
		if !e.starts(intent) {
			done()
			return nil, err
		}
		select {
		case <-ctx.Done():
			done()
			return nil, err
		case <-time.After(startPoll):
		}
	}
}

func (e *Engine) intent(ctx context.Context, workloadID string) (model.Intent, error) {
	workloads, err := e.store.Workloads(ctx)
	if err != nil {
		return model.Intent{}, err
	}
	index := slices.IndexFunc(workloads, func(workload store.Workload) bool { return workload.Intent.WorkloadID == workloadID })
	if index < 0 {
		return model.Intent{}, errors.New("this node has no such workload")
	}
	return workloads[index].Intent, nil
}

// starts reports whether the workload can answer soon.
func (e *Engine) starts(intent model.Intent) bool {
	statuses, problem := e.Statuses()
	status := statuses[intent.WorkloadID]
	if intent.Desired != model.DesiredRunning || problem != model.ReasonNone || status.Blocked {
		return false
	}
	return status.State != model.ObservedRunning || status.Stopping || time.Since(status.Instance.StartedAt) < startPeriod
}

// dialServing connects to the container that serves now. A new version can take over during the call, so after a failure it
// looks again and tries that one.
func (e *Engine) dialServing(ctx context.Context, intent model.Intent, port uint16) (net.Conn, error) {
	status, err := e.awake(ctx, intent.WorkloadID, time.Time{})
	if err != nil {
		return nil, err
	}
	dial := e.dialer(intent)
	opened, failed := dial(ctx, status.Instance.RuntimeID, port)
	if failed == nil {
		return opened, nil
	}
	looking, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	now := time.Now()
	e.Wake()
	latest, err := e.awake(looking, intent.WorkloadID, now)
	if err != nil || latest.Instance.RuntimeID == status.Instance.RuntimeID {
		return nil, failed
	}
	return dial(ctx, latest.Instance.RuntimeID, port)
}

// awake waits until a frozen workload runs, as seen after the given time.
func (e *Engine) awake(ctx context.Context, workloadID string, after time.Time) (model.WorkloadStatus, error) {
	for {
		statuses, _ := e.Statuses()
		status := statuses[workloadID]
		switch {
		case status.SampledAt.Before(after):
		case status.Stopping:
			return status, errors.New("the workload stops")
		case status.State == model.ObservedRunning:
			return status, nil
		case status.State != model.ObservedPaused || status.Blocked:
			return status, fmt.Errorf("the workload does not run, its state is %q", status.State)
		}
		select {
		case <-ctx.Done():
			return status, fmt.Errorf("the workload is asleep and does not wake: %s %s", status.Reason, status.Detail)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// use keeps a workload awake until the returned function runs. A second call of that function does nothing.
func (e *Engine) use(workloadID string) (done func()) {
	e.mutex.Lock()
	e.uses[workloadID]++
	e.mutex.Unlock()
	e.Wake()
	return sync.OnceFunc(func() {
		e.mutex.Lock()
		defer e.mutex.Unlock()
		e.lastUse[workloadID] = time.Now()
		if e.uses[workloadID]--; e.uses[workloadID] == 0 {
			delete(e.uses, workloadID)
		}
	})
}

func (e *Engine) used(workloadID string) bool {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	return e.uses[workloadID] > 0
}

// noteUse returns the last use. An agent that just started knows of none, so it counts from now.
func (e *Engine) noteUse(workloadID string, inUse bool, now time.Time) time.Time {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	if inUse || e.lastUse[workloadID].IsZero() {
		e.lastUse[workloadID] = now
	}
	return e.lastUse[workloadID]
}

// usedConnection ends the use of a workload when it closes.
type usedConnection struct {
	net.Conn
	done func()
}

func (c *usedConnection) Close() error {
	c.done()
	return c.Conn.Close()
}

// CloseWrite passes on the end of one direction.
func (c *usedConnection) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}
