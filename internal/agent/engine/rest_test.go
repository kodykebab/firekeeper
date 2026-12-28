package engine

import (
	"io"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// rests freezes a workload after ten minutes and stops it after one more hour.
func rests(intent *model.Intent) {
	freezes(intent)
	intent.StopAfter = model.Duration(time.Hour)
}

func (n *node) checkAtRest(name string) {
	n.t.Helper()
	if status := n.status(name); status.State != model.ObservedStopped || !status.Converged || status.Blocked {
		n.t.Fatalf("%s is not at rest: %+v", name, status)
	}
	n.checkRules()
}

func (n *node) serve(name string) {
	n.runtime.Serve(name, func(connection net.Conn) { io.Copy(io.Discard, connection); connection.Close() })
}

// TestRouteChange checks that a change of only the route touches no container, whatever its state.
func TestRouteChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.serve("web")
		n.want("web", rests)
		time.Sleep(time.Minute)
		quiet := func(when string) {
			t.Helper()
			before := n.runtime.Calls()
			n.reroute("web", when+".local")
			time.Sleep(time.Minute)
			n.kill()
			n.start()
			time.Sleep(time.Minute)
			if calls := n.runtime.Calls(); !slices.Equal(calls, before) {
				t.Errorf("%s: the new route caused %q", when, calls[len(before):])
			}
			if status := n.status("web"); !status.Converged || status.ObservedGeneration != n.intents["web"].Generation {
				t.Errorf("%s: %+v", when, status)
			}
			n.checkRules()
		}
		quiet("running")
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")
		quiet("frozen")
		time.Sleep(2 * time.Hour)
		n.checkAtRest("web")
		quiet("at-rest")

		// The next change of the container still replaces it.
		n.want("web", func(intent *model.Intent) { intent.Container.CPUs = 1 })
		time.Sleep(time.Minute)
		n.checkRunning("web")
	})
}

func TestStopAfterFreeze(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.serve("web")
		n.want("web", rests)
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")
		time.Sleep(30 * time.Minute)
		n.kill() // the time in the freezer survives a restart of the agent
		n.start()
		time.Sleep(28 * time.Minute)
		n.checkAsleep("web")
		before := n.runtime.Of("web")[0]
		time.Sleep(2 * time.Minute)
		n.checkAtRest("web")
		if calls := n.runtime.Calls(); !slices.Equal(calls[len(calls)-3:], []string{"freeze", "thaw", "stop"}) {
			t.Errorf("calls %q", calls)
		}
		n.kill()
		n.start()
		time.Sleep(24 * time.Hour)
		n.checkAtRest("web")

		connection, err := n.engine.Dial(t.Context(), "web", 80)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Hour)
		n.checkRunning("web")
		if after := n.runtime.Of("web")[0]; after.RuntimeID != before.RuntimeID {
			t.Error("the container was replaced")
		}
		connection.Close()
		time.Sleep(10*time.Minute + 2*time.Second)
		n.checkAsleep("web") // the next sleep starts with a freeze again
		time.Sleep(time.Hour)
		n.checkAtRest("web")

		n.runtime.Crash("web")
		n.want("web", rests)
		time.Sleep(time.Second)
		n.checkRunning("web")
	})
}

// TestManyRestsAreNoCrashLoop checks that a workload can start again more often than a crashing one.
func TestManyRestsAreNoCrashLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.want("web", func(intent *model.Intent) {
			intent.FreezeAfter, intent.StopAfter = model.Duration(10*time.Second), model.Duration(10*time.Second)
		})
		for range 20 {
			time.Sleep(time.Minute)
			n.checkAtRest("web")
			n.answers("web")
		}
	})
}

// TestVisitDuringRest connects at each moment on the way to the stop. The connection must reach a container that stays.
func TestVisitDuringRest(t *testing.T) {
	for _, call := range []string{"thaw", "stop"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					n := newNode(t)
					defer n.stop()
					n.serve("web")
					n.want("web", rests)
					connected := make(chan net.Conn, 1)
					visited := false
					n.runtime.SetHook(moment, func(name string) {
						if name != call || visited {
							return
						}
						visited = true
						go func() {
							connection, err := n.engine.Dial(t.Context(), "web", 80)
							if err != nil {
								t.Error(err)
							}
							connected <- connection
						}()
						time.Sleep(time.Second)
					})
					time.Sleep(71 * time.Minute)
					connection := <-connected
					if connection == nil {
						return
					}
					defer connection.Close()
					ended := make(chan struct{})
					go func() {
						connection.Read(make([]byte, 1))
						close(ended)
					}()
					time.Sleep(2 * time.Hour)
					n.checkRunning("web")
					select {
					case <-ended:
						t.Error("the connection reached a container that stopped")
					default:
					}
				})
			})
		}
	}
}

// TestDependencyStopsLast checks the order of a stop and of the next start.
func TestDependencyStopsLast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.want("db", rests)
		needsDatabase := func(intent *model.Intent) {
			freezes(intent)
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		}
		n.want("web", needsDatabase)
		time.Sleep(24 * time.Hour)
		n.checkAsleep("web")
		n.checkAsleep("db") // a stop would end the connections of the frozen web

		n.want("web", func(intent *model.Intent) { needsDatabase(intent); rests(intent) })
		time.Sleep(71*time.Minute + 10*time.Second)
		n.checkAtRest("web")
		n.checkRunning("db") // it was awake for the end of web
		time.Sleep(71 * time.Minute)
		n.checkAtRest("db")

		before := len(n.runtime.Calls())
		n.answers("web")
		n.checkRunning("db")
		n.checkRunning("web")
		if db, web := n.runtime.Of("db")[0], n.runtime.Of("web")[0]; web.StartedAt.Before(db.StartedAt) {
			t.Error("web started before its database")
		}
		if calls := n.runtime.Calls()[before:]; !slices.Equal(calls, []string{"start", "start"}) {
			t.Errorf("calls %q", calls)
		}
	})
}

func TestKillDuringRest(t *testing.T) {
	for _, call := range []string{"thaw", "stop", "start"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					n := newNode(t)
					defer func() { n.stop() }()
					n.serve("web")
					n.want("web", rests)
					time.Sleep(11 * time.Minute)
					killed := false
					n.runtime.SetHook(moment, func(name string) {
						if name == call && !killed {
							killed = true
							n.store.Close()
							n.cancel()
						}
					})
					if call == "start" {
						time.Sleep(time.Hour)
						n.checkAtRest("web")
						n.engine.use("web")
					}
					<-n.done
					checkOpenOperation(t, n.path, call)
					n.start()
					time.Sleep(3 * time.Hour)
					n.checkAtRest("web")
					n.answers("web")
					n.checkRunning("web")
				})
			})
		}
	}
}

// TestRestIgnoresStop checks that a container without a reaction to the signal is never killed and still answers.
func TestRestIgnoresStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.runtime.IgnoreStop["web"] = true
		n.want("web", rests)
		time.Sleep(72 * time.Minute)
		if status := n.status("web"); status.Reason != model.ReasonStopTimeout || !status.Blocked {
			t.Errorf("%+v", status)
		}
		n.answers("web")
		n.checkRules()
	})
}
