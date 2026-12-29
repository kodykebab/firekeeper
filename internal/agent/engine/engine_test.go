package engine

import (
	"context"
	"log/slog"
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
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

var authority = model.Authority{ID: "home", Epoch: 1}

// node is an agent that the test can kill and start again.
type node struct {
	t       *testing.T
	path    string
	runtime *fake.Containers
	vms     *fake.VMs
	store   *store.Store
	engine  *Engine
	intents map[string]model.Intent
	volume  atomic.Pointer[string] // why no volume is ready
	// beforeStart changes the next engine before it runs.
	beforeStart func(*Engine)
	stills      sync.WaitGroup

	cancel context.CancelFunc
	done   chan struct{}
}

func newNode(t *testing.T) *node {
	n := &node{t: t, path: filepath.Join(t.TempDir(), "agent.db"), runtime: fake.New(), vms: fake.NewVMs(), intents: map[string]model.Intent{}}
	database, err := store.Create(n.path, authority)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	n.start()
	return n
}

func (n *node) start() {
	n.t.Helper()
	database, err := store.Open(n.path)
	if err != nil {
		n.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.store, n.cancel, n.done = database, cancel, make(chan struct{})
	n.engine = New(Options{
		Store: database, Containers: n.runtime, VMs: n.vms, Log: slog.New(slog.NewTextHandler(n.t.Output(), nil)),
		CheckVolume: func(model.Volume) string { return n.volumeProblem() },
	})
	if n.beforeStart != nil {
		n.beforeStart(n.engine)
		n.beforeStart = nil
	}
	go func(engine *Engine, done chan struct{}) {
		defer close(done)
		engine.Run(ctx)
	}(n.engine, n.done)
}

// kill ends the agent without a chance to save anything more.
func (n *node) kill() {
	n.runtime.LoseReplies()
	n.store.Close()
	n.cancel()
	<-n.done
}

func (n *node) stop() {
	n.cancel()
	<-n.done
	n.store.Close()
}

// want changes the intent of a workload and sends the complete node intent.
func (n *node) want(name string, change func(*model.Intent)) {
	n.t.Helper()
	intent, found := n.intents[name]
	if !found {
		intent = model.Intent{
			WorkloadID: name, Stack: "notes", Name: name, Desired: model.DesiredRunning,
			StopTimeout: model.Duration(30 * time.Second),
			Container:   &model.Container{Image: "example/" + name + ":1", MemoryBytes: 1 << 20},
		}
	}
	intent.NextGeneration()
	change(&intent)
	n.intents[name] = intent
	if err := n.accept(); err != nil {
		n.t.Fatal(err)
	}
	n.engine.Wake()
}

// reroute changes only the route, as the controller does it.
func (n *node) reroute(name, host string) {
	n.t.Helper()
	kept := n.intents[name].InstanceGeneration()
	n.want(name, func(intent *model.Intent) {
		intent.ContainerGeneration, intent.Route = kept, &model.Route{Host: host, Port: 80}
	})
}

func (n *node) accept() error {
	message := model.NodeIntent{Authority: authority}
	for _, intent := range n.intents {
		encoded, err := model.NewEncodedIntent(intent)
		if err != nil {
			n.t.Fatal(err)
		}
		message.Workloads = append(message.Workloads, encoded)
	}
	return n.store.Accept(context.Background(), message)
}

func (n *node) volumeProblem() string {
	if problem := n.volume.Load(); problem != nil {
		return *problem
	}
	return ""
}

func (n *node) status(name string) model.WorkloadStatus {
	statuses, _ := n.engine.Statuses()
	return statuses[name]
}

// checkRunning checks that exactly one container runs, at the generation of the intent.
func (n *node) checkRunning(name string) {
	n.t.Helper()
	containers := n.runtime.Of(name)
	if len(containers) != 1 || containers[0].State != model.ObservedRunning || containers[0].Generation != n.intents[name].InstanceGeneration() {
		n.t.Errorf("%s: containers %+v, status %+v", name, containers, n.status(name))
	}
	n.checkRules()
}

func (n *node) checkRules() {
	n.t.Helper()
	if violations := append(n.runtime.Violations(), n.vms.Violations()...); len(violations) > 0 {
		n.t.Fatalf("broken rules: %q", violations)
	}
}

func keep(*model.Intent) {}

func stopped(intent *model.Intent) { intent.Desired = model.DesiredStopped }

func TestStartReplaceStopRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", keep)
		time.Sleep(time.Second)
		n.checkRunning("web")
		n.want("web", func(intent *model.Intent) { intent.Container.CPUs = 2 })
		time.Sleep(planner.SwitchUptime + time.Second)
		n.checkRunning("web")
		n.want("web", stopped)
		time.Sleep(time.Second)
		if status := n.status("web"); !status.Converged || status.State != model.ObservedStopped {
			t.Errorf("stop: %+v", status)
		}
		n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
		time.Sleep(time.Second)
		if containers := n.runtime.Of("web"); len(containers) != 0 {
			t.Errorf("remove: %+v", containers)
		}
		delete(n.intents, "web")
		if err := n.accept(); err != nil {
			t.Errorf("the finished removal is a conflict: %v", err)
		}
		n.checkRules()
	})
}

// TestCrashRestartsWithoutEvents ends a container and loses the event about it.
func TestCrashRestartsWithoutEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", keep)
		time.Sleep(time.Second)
		n.runtime.Crash("web")
		time.Sleep(time.Second)
		n.checkRunning("web")
		n.runtime.DropEvents(true)
		n.runtime.Crash("web")
		time.Sleep(sweepInterval + time.Second)
		n.checkRunning("web")
	})
}

// TestAgentStopsDuringPull ends the agent more often than a pull can fail.
func TestAgentStopsDuringPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		n.runtime.SetPlan(func(call string) fake.Outcome {
			if call == "pull" {
				return fake.Outcome{Delay: 5 * time.Minute}
			}
			return fake.Outcome{}
		})
		n.want("web", keep)
		for range 4 * planner.MaximumAttempts {
			time.Sleep(time.Minute)
			n.stop()
			n.start()
		}
		time.Sleep(6 * time.Minute)
		n.checkRunning("web")
		n.stop()
	})
}

// TestOutageOfRegistry also restarts the agent, which must not forget the outage.
func TestOutageOfRegistry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.runtime.SetPlan(func(call string) fake.Outcome { return fake.Outcome{Unavailable: call == "pull"} })
		n.want("web", keep)
		time.Sleep(3 * time.Hour)
		if status := n.status("web"); status.Blocked || status.Reason != model.ReasonImageUnavailable || !strings.Contains(status.Detail, "planned outage") {
			t.Fatalf("%+v", status)
		}
		n.kill()
		n.start()
		time.Sleep(time.Second)
		n.runtime.SetPlan(nil)
		time.Sleep(6 * time.Minute)
		n.checkRunning("web")
	})
}

func TestCrashLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", keep)
		for range 12 {
			time.Sleep(5 * time.Second)
			n.runtime.Crash("web")
			n.kill()
			n.start()
		}
		time.Sleep(time.Hour)
		starts := 0
		for _, call := range n.runtime.Calls() {
			if call == "start" {
				starts++
			}
		}
		if status := n.status("web"); starts != 5 || status.Reason != model.ReasonCrashLoop || !status.Blocked || status.State != model.ObservedCrashed {
			t.Fatalf("%d starts, %+v", starts, status)
		}
		n.want("web", keep) // a retry is a new generation
		time.Sleep(time.Second)
		n.checkRunning("web")
	})
}

func TestStopTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.IgnoreStop["web"] = true
		n.want("web", keep)
		time.Sleep(time.Second)
		n.want("web", stopped)
		time.Sleep(time.Hour)
		if status := n.status("web"); status.Reason != model.ReasonStopTimeout || status.State != model.ObservedRunning {
			t.Fatalf("%+v", status)
		}
		if calls := n.runtime.Calls(); slices.Contains(calls, "kill") || calls[len(calls)-1] != "stop" || calls[len(calls)-2] != "start" {
			t.Fatalf("the stop was not sent exactly once: %q", calls)
		}
		n.runtime.Crash("web") // the container ends late
		time.Sleep(time.Second)
		if status := n.status("web"); !status.Converged {
			t.Fatalf("the late stop did not complete: %+v", status)
		}
		n.checkRules()
	})
}

func TestForcedStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.IgnoreStop["web"], n.runtime.AllowKill["web"] = true, true
		n.want("web", keep)
		time.Sleep(time.Second)
		n.want("web", func(intent *model.Intent) { intent.Desired, intent.ForceStop = model.DesiredStopped, true })
		time.Sleep(time.Second)
		if status := n.status("web"); !status.Converged || status.State != model.ObservedStopped {
			t.Fatalf("%+v", status)
		}
	})
}

func TestDependencyOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		problem := "not mounted"
		n.volume.Store(&problem)
		n.want("db", func(intent *model.Intent) { intent.Volumes = []model.Volume{{Name: "data"}} })
		n.want("web", func(intent *model.Intent) {
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		})
		time.Sleep(time.Minute)
		if len(n.runtime.Calls()) != 0 || n.status("db").Reason != model.ReasonVolumeNotReady || n.status("web").Reason != model.ReasonDependency {
			t.Fatalf("calls %q, db %+v, web %+v", n.runtime.Calls(), n.status("db"), n.status("web"))
		}
		n.volume.Store(nil)
		time.Sleep(sweepInterval + time.Second)
		n.checkRunning("db")
		n.checkRunning("web")
		if n.runtime.Of("web")[0].StartedAt.Before(n.runtime.Of("db")[0].StartedAt) {
			t.Error("web started before db")
		}
	})
}

func TestUnwritableStateStopsChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		n.want("web", keep)
		time.Sleep(time.Second)
		before := len(n.runtime.Calls())
		n.store.Close()
		n.runtime.Crash("web")
		time.Sleep(time.Minute)
		if _, problem := n.engine.Statuses(); problem != model.ReasonStateUnwritable || len(n.runtime.Calls()) != before {
			t.Errorf("problem %q, calls %q", problem, n.runtime.Calls())
		}
		n.kill()
	})
}
