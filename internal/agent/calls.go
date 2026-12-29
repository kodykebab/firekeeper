package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

// callInterval is how soon the agent notices that the clock changed.
const callInterval = 30 * time.Second

// calls sends requests to the workloads at set times. A call that began never repeats, because the workload may have done
// its work already.
type calls struct {
	store *store.Store
	// dial wakes a workload that sleeps.
	dial    func(ctx context.Context, workloadID string, port uint16) (net.Conn, error)
	log     *slog.Logger
	changed func()
	// due gets a value when the settings changed.
	due chan struct{}

	// Only run uses open. It holds the calls that wait for an answer.
	open     map[store.CallKey]bool
	finished chan finishedCall
	workers  sync.WaitGroup

	mutex    sync.Mutex
	statuses map[string][]model.CallStatus
}

type finishedCall struct {
	key store.CallKey
	run model.TaskRun
}

func newCalls(database *store.Store, dial func(context.Context, string, uint16) (net.Conn, error), log *slog.Logger, changed func()) *calls {
	return &calls{store: database, dial: dial, log: log, changed: changed, due: make(chan struct{}, 1), open: map[store.CallKey]bool{}, finished: make(chan finishedCall)}
}

func (c *calls) wake() {
	select {
	case c.due <- struct{}{}:
	default:
	}
}

// of returns the state of the calls of a workload.
func (c *calls) of(workloadID string) []model.CallStatus {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.statuses[workloadID]
}

// next returns the time of the next call, or zero.
func (c *calls) next() (at time.Time) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, statuses := range c.statuses {
		for _, status := range statuses {
			if !status.NextAt.IsZero() && (at.IsZero() || status.NextAt.Before(at)) {
				at = status.NextAt
			}
		}
	}
	return at
}

func (c *calls) run(ctx context.Context) {
	defer c.workers.Wait()
	for {
		if err := c.pass(ctx); err != nil && ctx.Err() == nil {
			c.log.Error("cannot start the calls that are due", "error", err)
		}
		wait := callInterval
		if next := c.next(); !next.IsZero() {
			wait = min(wait, max(time.Until(next), 0))
		}
		select {
		case <-ctx.Done():
			return
		case <-c.due:
		case <-time.After(wait):
		case done := <-c.finished:
			delete(c.open, done.key)
			if err := c.finish(ctx, done); err != nil && ctx.Err() == nil {
				c.log.Error("cannot save the result of a call", "error", err)
			}
		}
	}
}

// pass starts the calls that are due.
func (c *calls) pass(ctx context.Context) error {
	workloads, err := c.store.Workloads(ctx)
	if err != nil {
		return err
	}
	records, err := c.store.Calls(ctx)
	if err != nil {
		return err
	}
	statuses := map[string][]model.CallStatus{}
	for _, workload := range workloads {
		if workload.Finished {
			continue
		}
		for _, call := range workload.Intent.Calls {
			key := store.CallKey{WorkloadID: workload.Intent.WorkloadID, Path: call.Path, Schedule: call.Schedule}
			record, err := c.advance(ctx, workload.Intent, call, records[key])
			if err != nil {
				return err
			}
			delete(records, key)
			status := model.CallStatus{Path: call.Path, Schedule: call.Schedule, MissedAt: record.MissedAt, Last: record.Last}
			if answers(workload.Intent) {
				status.NextAt = model.NextTime(call.Schedule, record.CheckedAt)
			}
			statuses[key.WorkloadID] = append(statuses[key.WorkloadID], status)
		}
	}
	for key := range records {
		if err := c.store.ForgetCall(ctx, key); err != nil {
			return err
		}
	}
	c.publish(statuses)
	return nil
}

// answers reports whether the workload should run, so that a call without an answer is a failure.
func answers(intent model.Intent) bool {
	waitsForDeploy := intent.Container != nil && intent.Container.Build != nil && intent.Container.Image == ""
	return intent.Desired == model.DesiredRunning && !waitsForDeploy
}

// advance saves the new record of a call, and starts the call if it is due.
func (c *calls) advance(ctx context.Context, intent model.Intent, call model.Call, record store.CallRecord) (store.CallRecord, error) {
	key, now, before := store.CallKey{WorkloadID: intent.WorkloadID, Path: call.Path, Schedule: call.Schedule}, time.Now(), record
	if record.CheckedAt.IsZero() || record.CheckedAt.Sub(now) > planner.TaskLateness {
		record.CheckedAt = now // a new call, or the clock was wrong before
	}
	if !record.WantedAt.IsZero() && !c.open[key] {
		record.Last = model.TaskRun{WantedAt: record.WantedAt, FinishedAt: now, Problem: "the agent stopped before the answer came"}
		record.WantedAt = time.Time{}
	}
	due, wanted := planner.Due(call.Schedule, record.CheckedAt, now)
	starts := !wanted.IsZero() && !c.open[key] && answers(intent)
	if !due.IsZero() {
		record.CheckedAt = now
	}
	if starts {
		record.WantedAt = wanted
	} else if !due.IsZero() && answers(intent) {
		record.MissedAt = due
	}
	if record == before {
		return record, nil
	}
	if err := c.store.SaveCall(ctx, key, record); err != nil || !starts {
		return record, err
	}
	c.open[key] = true
	c.workers.Go(func() {
		done := finishedCall{key, c.send(ctx, intent, call, wanted)}
		select {
		case <-ctx.Done():
		case c.finished <- done:
		}
	})
	return record, nil
}

func (c *calls) finish(ctx context.Context, done finishedCall) error {
	records, err := c.store.Calls(ctx)
	if err != nil {
		return err
	}
	record, known := records[done.key]
	if !known {
		return nil // the workload lost the call meanwhile
	}
	record.WantedAt, record.Last = time.Time{}, done.run
	return c.store.SaveCall(ctx, done.key, record)
}

func (c *calls) publish(statuses map[string][]model.CallStatus) {
	c.mutex.Lock()
	same := reflect.DeepEqual(c.statuses, statuses)
	c.statuses = statuses
	c.mutex.Unlock()
	if !same {
		c.changed()
	}
}

func (c *calls) send(ctx context.Context, intent model.Intent, call model.Call, wanted time.Time) model.TaskRun {
	run := model.TaskRun{WantedAt: wanted, StartedAt: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(call.Timeout))
	defer cancel()
	err := c.request(ctx, intent, call)
	run.FinishedAt = time.Now()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil:
		run.Problem = "it did not answer within " + call.Timeout.String()
	case err != nil:
		run.Problem = err.Error()
	}
	return run
}

// request succeeds when the workload answers with a status from 200 to 299.
func (c *calls) request(ctx context.Context, intent model.Intent, call model.Call) error {
	connection, err := c.dial(ctx, intent.WorkloadID, call.Port)
	if err != nil {
		return err
	}
	defer connection.Close()
	host := intent.Name
	if intent.Route != nil {
		host = intent.Route.Host
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+host+call.Path, nil)
	if err != nil {
		return err
	}
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) { return connection, nil }},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		if failure := (*url.Error)(nil); errors.As(err, &failure) {
			return failure.Err
		}
		return err
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return fmt.Errorf("the answer is not complete: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("it answered with status %d", response.StatusCode)
	}
	return nil
}
