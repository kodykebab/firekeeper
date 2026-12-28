package engine

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

// startupInterval is the longest pause between checks before the first healthy result.
const startupInterval = 2 * time.Second

// dialer connects to a port of one instance.
type dialer func(ctx context.Context, runtimeID string, port uint16) (net.Conn, error)

// monitor checks one run of one instance until it is stopped.
type monitor struct {
	check     model.HealthCheck
	runtimeID string
	startedAt time.Time
	dial      dialer
	changed   func()
	cancel    context.CancelFunc

	mutex  sync.Mutex
	health model.Health
}

func (m *monitor) result() model.Health {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return m.health
}

func (m *monitor) run(ctx context.Context) {
	interval := time.Duration(m.check.Interval)
	failures, healthyAt := 0, time.Now()
	for {
		err := probe(ctx, m.check, m.runtimeID, m.dial)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err == nil:
			failures, healthyAt = 0, time.Now()
			m.set(model.HealthHealthy)
		default:
			failures++
			// Checks are frequent after a start, so the number of failures alone would be too strict.
			if failures >= m.check.Failures && time.Since(healthyAt) >= time.Duration(m.check.Failures-1)*interval {
				m.set(model.HealthUnhealthy)
			}
		}
		pause := interval
		if m.result() == model.HealthUnknown {
			pause = min(interval, startupInterval)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func (m *monitor) set(health model.Health) {
	m.mutex.Lock()
	changed := m.health != health
	m.health = health
	m.mutex.Unlock()
	if changed {
		m.changed()
	}
}

// probe runs a check once.
func probe(ctx context.Context, check model.HealthCheck, runtimeID string, dial dialer) error {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(check.Timeout))
	defer cancel()
	if check.Kind == model.HealthTCP {
		connection, err := dial(ctx, runtimeID, check.Port)
		if err != nil {
			return err
		}
		return connection.Close()
	}
	client := http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dial(ctx, runtimeID, check.Port)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+check.Path, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return fmt.Errorf("the status is %d", response.StatusCode)
	}
	return nil
}

// health returns the health of the running instance. It starts, replaces and stops its monitor.
func (e *Engine) health(ctx context.Context, input planner.Input) model.Health {
	intent := input.Intent
	var running *model.Instance
	for index, instance := range input.Instances {
		if instance.State == model.ObservedRunning && (intent.IsVM() || input.Record.Serves(instance, intent.InstanceGeneration())) {
			running = &input.Instances[index]
		}
	}
	current := e.monitors[intent.WorkloadID]
	if intent.Health == nil || running == nil || intent.Health.Kind == model.HealthRuntime {
		e.stopMonitor(intent.WorkloadID)
		if running != nil && intent.Health != nil {
			return running.Health
		}
		return model.HealthUnknown
	}
	if current != nil && current.runtimeID == running.RuntimeID && current.startedAt.Equal(running.StartedAt) && current.check == *intent.Health {
		return current.result()
	}
	e.stopMonitor(intent.WorkloadID)
	ctx, cancel := context.WithCancel(ctx)
	started := &monitor{
		check: *intent.Health, runtimeID: running.RuntimeID, startedAt: running.StartedAt,
		dial: e.dialer(intent), changed: e.Wake, cancel: cancel,
	}
	e.monitors[intent.WorkloadID] = started
	e.workers.Go(func() { started.run(ctx) })
	return model.HealthUnknown
}

func (e *Engine) stopMonitor(workloadID string) {
	if current := e.monitors[workloadID]; current != nil {
		current.cancel()
		delete(e.monitors, workloadID)
	}
}

// dialer returns how the checks reach the workload.
func (e *Engine) dialer(intent model.Intent) dialer {
	if intent.IsVM() {
		return e.vms.Dial
	}
	return e.containers.Dial
}
