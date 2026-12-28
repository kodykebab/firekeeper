package engine

import (
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func freezes(intent *model.Intent) { intent.FreezeAfter = model.Duration(10 * time.Minute) }

// checkAsleep checks that the container is frozen and that nobody needs to act.
func (n *node) checkAsleep(name string) {
	n.t.Helper()
	if status := n.status(name); status.State != model.ObservedPaused || !status.Converged || status.Blocked {
		n.t.Fatalf("%s is not asleep: %+v", name, status)
	}
	n.checkRules()
}

func TestFreezeWhenIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.runtime.Serve("web", func(connection net.Conn) { connection.Read(make([]byte, 1)) })
		n.want("web", freezes)
		time.Sleep(9 * time.Minute)
		n.checkRunning("web")
		time.Sleep(time.Minute + time.Second)
		n.checkAsleep("web")

		n.kill()
		n.start()
		time.Sleep(time.Hour)
		n.checkAsleep("web")

		start := time.Now()
		connection, err := n.engine.Dial(t.Context(), "web", 80)
		if err != nil || time.Since(start) > time.Second {
			t.Fatalf("the connection took %s: %v", time.Since(start), err)
		}
		time.Sleep(time.Hour)
		n.checkRunning("web")
		connection.Close()
		connection.Close()
		time.Sleep(10*time.Minute - 2*time.Second)
		n.checkRunning("web")
		time.Sleep(4 * time.Second)
		n.checkAsleep("web")

		n.want("web", stopped)
		time.Sleep(time.Second)
		calls := n.runtime.Calls()
		if status := n.status("web"); status.State != model.ObservedStopped || !status.Converged || !slices.Equal(calls[len(calls)-2:], []string{"thaw", "stop"}) {
			t.Errorf("the stop of a frozen container: %+v, %q", status, calls)
		}
	})
}

func TestLeaseKeepsAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", freezes)
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")

		lease := func(id string, duration time.Duration) {
			t.Helper()
			if err := n.store.SetLease(t.Context(), "web", id, time.Now().Add(duration)); err != nil {
				t.Fatal(err)
			}
			n.engine.Wake()
			time.Sleep(time.Second)
		}
		lease("first", 2*time.Hour)
		n.checkRunning("web")
		n.want("web", freezes) // a new generation keeps the lease
		time.Sleep(time.Hour)
		n.kill()
		n.start()
		time.Sleep(59 * time.Minute)
		n.checkRunning("web")
		if status := n.status("web"); status.LeaseID != "first" || time.Until(status.AwakeUntil) > time.Minute {
			t.Errorf("%+v", status)
		}
		time.Sleep(12 * time.Minute)
		n.checkAsleep("web")

		lease("second", time.Hour)
		lease("third", 0)
		if status := n.status("web"); status.LeaseID != "third" || !status.AwakeUntil.IsZero() {
			t.Errorf("%+v", status)
		}
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")
	})
}

// TestHostStopWakesFrozen covers a shutdown of the host. Only an awake container can end cleanly.
func TestHostStopWakesFrozen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		names := []string{"a", "b", "c", "d", "e", "f"}
		for _, name := range names {
			n.want(name, freezes)
		}
		n.want("paused", freezes)
		time.Sleep(time.Minute)
		n.runtime.Pause("paused")
		time.Sleep(10 * time.Minute)
		n.checkAsleep("a")

		start := time.Now()
		n.engine.PrepareForStop(t.Context())
		if time.Since(start) > time.Second {
			t.Errorf("the host waited for %s", time.Since(start))
		}
		for _, name := range names {
			if state := n.runtime.Of(name)[0].State; state != model.ObservedRunning {
				t.Errorf("%s is %s", name, state)
			}
		}
		if state := n.runtime.Of("paused")[0].State; state != model.ObservedPaused {
			t.Errorf("the container that another tool paused is %s", state)
		}
		time.Sleep(time.Hour)
		n.checkRunning("a") // it does not freeze again
		n.engine.Resume()
		time.Sleep(time.Second)
		n.checkAsleep("a")
	})
}

func TestFreezeKeepsDependenciesAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("db", freezes)
		n.want("web", func(intent *model.Intent) {
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		})
		time.Sleep(time.Hour)
		n.checkRunning("db") // web never sleeps

		n.want("web", freezes)
		time.Sleep(10*time.Minute + 2*time.Second)
		n.checkAsleep("web")
		time.Sleep(10*time.Minute + 2*time.Second)
		n.checkAsleep("db")
		before := len(n.runtime.Calls())
		done := n.engine.use("web")
		time.Sleep(time.Second)
		n.checkRunning("db")
		n.checkRunning("web")
		if calls := n.runtime.Calls()[before:]; !slices.Equal(calls, []string{"thaw", "thaw"}) {
			t.Errorf("calls %q", calls)
		}
		done()
	})
}

func TestPauseOfAnotherToolStillBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", freezes)
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")
		// Another tool ends the freeze, and later it pauses the same container for its own reason.
		if err := n.runtime.Thaw(t.Context(), n.runtime.Of("web")[0].RuntimeID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		n.runtime.Pause("web")
		time.Sleep(time.Hour)
		if status := n.status("web"); status.Reason != model.ReasonPaused || !status.Blocked {
			t.Errorf("%+v", status)
		}
		if _, err := n.engine.Dial(t.Context(), "web", 80); err == nil {
			t.Error("a connection to a blocked workload worked")
		}
		n.checkRules()
	})
}

func TestKillDuringFreezeAndThaw(t *testing.T) {
	for _, call := range []string{"freeze", "thaw"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					n := newNode(t)
					defer func() { n.stop() }()
					killed := false
					n.runtime.SetHook(moment, func(name string) {
						if name == call && !killed {
							killed = true
							n.store.Close()
							n.cancel()
						}
					})
					n.want("web", freezes)
					time.Sleep(11 * time.Minute)
					if call == "thaw" {
						n.checkAsleep("web")
						n.engine.use("web")
					}
					<-n.done
					checkOpenOperation(t, n.path, call)
					n.start()
					time.Sleep(11 * time.Minute)
					n.checkAsleep("web")
					n.engine.use("web")
					time.Sleep(time.Second)
					n.checkRunning("web")
				})
			})
		}
	}
}

// TestPauseAfterUnsavedThaw covers an agent that dies during a thaw and then sees the container only once before
// another tool pauses it.
func TestPauseAfterUnsavedThaw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", freezes)
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")

		n.runtime.SetPlan(func(string) fake.Outcome { return fake.Outcome{Delay: time.Second} })
		n.engine.use("web")
		time.Sleep(500 * time.Millisecond)
		n.kill()
		lists := 0
		n.runtime.SetPlan(func(call string) fake.Outcome {
			if call == "list" {
				lists++
			}
			return fake.Outcome{Refuse: lists > 1}
		})
		n.start()
		time.Sleep(time.Second)
		n.runtime.Pause("web")
		n.runtime.SetPlan(nil)
		time.Sleep(time.Minute)
		if status := n.status("web"); status.Reason != model.ReasonPaused || !status.Blocked {
			t.Errorf("%+v", status)
		}
		n.checkRules()
	})
}

// TestFailedFreeze checks that a runtime without a freezer does not harm the workload.
func TestFailedFreeze(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.SetPlan(func(call string) (outcome fake.Outcome) { outcome.Refuse = call == "freeze"; return outcome })
		n.want("web", freezes)
		time.Sleep(time.Hour)
		n.checkRunning("web")
		if status := n.status("web"); !status.Converged || status.Blocked {
			t.Errorf("%+v", status)
		}
		if calls := len(n.runtime.Calls()); calls > 110 {
			t.Errorf("%d calls in an hour", calls)
		}
	})
}
