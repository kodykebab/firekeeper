package agent

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// caller runs the calls of one node against an app that the test plays.
type caller struct {
	*testing.T
	store  *store.Store
	intent model.Intent
	calls  *calls
	stop   func()
	status atomic.Int64 // the answer of the app. Zero means none

	mutex    sync.Mutex
	requests []string
}

func newCaller(t *testing.T) *caller {
	authority := model.Authority{ID: "a", Epoch: 1}
	database, err := store.Create(filepath.Join(t.TempDir(), "agent.db"), authority)
	if err != nil {
		t.Fatal(err)
	}
	c := &caller{T: t, store: database, intent: model.Intent{
		WorkloadID: "w1", Stack: "notes", Name: "web", Desired: model.DesiredRunning, StopTimeout: model.Duration(time.Second),
		Container: &model.Container{Image: "example/web:1", MemoryBytes: 1 << 20}, Route: &model.Route{Host: "notes.local", Port: 8080},
	}}
	c.status.Store(200)
	c.want(func(intent *model.Intent) {
		intent.Calls = []model.Call{{Path: "/cleanup", Port: 8080, Schedule: "@hourly", Timeout: model.Duration(time.Minute)}}
	})
	c.start()
	return c
}

func (c *caller) want(change func(*model.Intent)) {
	c.Helper()
	change(&c.intent)
	c.intent.NextGeneration()
	content, err := c.intent.Encode()
	if err != nil {
		c.Fatal(err)
	}
	if err := c.store.Accept(c.Context(), model.NodeIntent{Authority: model.Authority{ID: "a", Epoch: 1}, Workloads: []model.EncodedIntent{
		{WorkloadID: "w1", Generation: c.intent.Generation, Hash: model.ContentHash(content), Content: content},
	}}); err != nil {
		c.Fatal(err)
	}
}

func (c *caller) start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.calls = newCalls(c.store, c.dial, slog.New(slog.NewTextHandler(c.Output(), nil)), func() {})
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.calls.run(ctx)
	}()
	c.stop = func() { cancel(); <-done }
	synctest.Wait()
}

func (c *caller) seen() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return slices.Clone(c.requests)
}

func (c *caller) dial(_ context.Context, workloadID string, _ uint16) (net.Conn, error) {
	near, far := net.Pipe()
	go func() {
		defer far.Close()
		request, err := http.ReadRequest(bufio.NewReader(far))
		if err != nil {
			return
		}
		c.mutex.Lock()
		c.requests = append(c.requests, request.Method+" "+request.Host+request.URL.Path+" in "+workloadID)
		c.mutex.Unlock()
		status := int(c.status.Load())
		if status == 0 {
			io.Copy(io.Discard, far)
			return
		}
		(&http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Body: http.NoBody}).Write(far)
	}()
	return near, nil
}

// nextHour sleeps until just after the next call.
func (c *caller) nextHour() {
	time.Sleep(time.Until(model.NextTime("@hourly", time.Now())) + time.Second)
	synctest.Wait()
}

func (c *caller) check(what string, requests int, problem string) model.CallStatus {
	c.Helper()
	statuses := c.calls.of("w1")
	if len(statuses) != 1 {
		c.Fatalf("%s: %+v", what, statuses)
	}
	if got := statuses[0]; len(c.seen()) != requests || got.Last.Problem != problem {
		c.Errorf("%s: %d requests and %+v, want %d and the problem %q", what, len(c.seen()), got, requests, problem)
	}
	return statuses[0]
}

func TestCallHappensAtItsTimes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCaller(t)
		defer c.store.Close()
		if status := c.check("a new call", 0, ""); !status.NextAt.Equal(model.NextTime("@hourly", time.Now())) {
			t.Errorf("next at %v", status.NextAt)
		}
		c.nextHour()
		if status := c.check("the first time", 1, ""); status.Last.WantedAt.IsZero() || c.seen()[0] != "POST notes.local/cleanup in w1" {
			t.Errorf("%q, %+v", c.seen(), status)
		}
		c.status.Store(302)
		c.nextHour()
		c.check("a redirect", 2, "it answered with status 302")
		c.status.Store(0)
		c.nextHour()
		time.Sleep(time.Minute)
		synctest.Wait()
		c.check("no answer", 3, "it did not answer within 1m")
		c.status.Store(200)
		c.nextHour()
		c.check("it works again", 4, "")

		c.want(func(intent *model.Intent) { intent.Desired = model.DesiredStopped })
		c.nextHour()
		if status := c.check("a stopped workload", 4, ""); !status.NextAt.IsZero() || !status.MissedAt.IsZero() {
			t.Errorf("%+v", status)
		}
		c.stop()
	})
}

// TestCallNeverRepeats ends the agent during a call and while calls are due.
func TestCallNeverRepeats(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCaller(t)
		defer c.store.Close()
		c.status.Store(0)
		c.nextHour()
		c.stop()
		c.start()
		c.check("the agent ended during the call", 1, "the agent stopped before the answer came")
		c.status.Store(200)
		c.stop()
		time.Sleep(time.Until(model.NextTime("@hourly", time.Now())) + 30*time.Minute)
		c.start()
		if status := c.check("half an hour late", 2, ""); !status.MissedAt.IsZero() {
			t.Errorf("%+v", status)
		}
		c.stop()
		first := model.NextTime("@hourly", time.Now())
		time.Sleep(time.Until(first) + 5*time.Hour + 30*time.Minute)
		c.want(func(intent *model.Intent) { intent.Calls[0].Schedule = "0 */1 * * *" })
		c.start()
		c.check("a new schedule", 2, "")
		c.want(func(intent *model.Intent) { intent.Calls[0].Schedule = "@hourly" })
		time.Sleep(callInterval)
		synctest.Wait()
		c.check("the old schedule again", 2, "")
		c.stop()
	})
}

func TestMissedCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCaller(t)
		defer c.store.Close()
		c.want(func(intent *model.Intent) { intent.Calls[0].Schedule = "0 3 * * *" })
		time.Sleep(callInterval)
		synctest.Wait()
		c.stop()
		due := model.NextTime("0 3 * * *", time.Now())
		time.Sleep(time.Until(due) + 2*time.Hour)
		c.start()
		if status := c.check("two hours late", 0, ""); !status.MissedAt.Equal(due) || !status.NextAt.After(time.Now()) {
			t.Errorf("%+v, want it missed at %v", status, due)
		}
		c.want(func(intent *model.Intent) {
			intent.Calls = append(intent.Calls, model.Call{Path: "/" + strings.Repeat("a", 10), Port: 8080, Schedule: "* * * * *", Timeout: model.Duration(10 * time.Minute)})
		})
		c.status.Store(0)
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		if status := c.calls.of("w1")[1]; len(c.seen()) != 1 || status.MissedAt.IsZero() {
			t.Errorf("a call met another one: %q, %+v", c.seen(), status)
		}
		c.stop()
	})
}
