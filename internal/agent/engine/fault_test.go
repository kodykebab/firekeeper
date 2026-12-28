package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// TestKillAtEachStep ends the agent before and after each call to the runtime.
func TestKillAtEachStep(t *testing.T) {
	for _, call := range []string{"pull", "create", "start", "stop", "delete"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { killAt(t, call, moment) })
			})
		}
	}
}

func killAt(t *testing.T, call, moment string) {
	n := newNode(t)
	defer func() { n.stop() }()
	n.want("web", keep)
	time.Sleep(time.Second)

	killed := false
	hook := func(name string) {
		if name == call && !killed {
			killed = true
			n.store.Close()
			n.cancel()
		}
	}
	n.runtime.SetHook(moment, hook)
	// A new image needs every call: pull, stop, create, start and delete.
	n.want("web", func(intent *model.Intent) { intent.Container.Image = "example/web:2" })
	<-n.done
	if !killed {
		t.Fatal("the agent did not make this call")
	}
	if call != "pull" {
		checkOpenOperation(t, n.path, call)
	}
	n.start()
	time.Sleep(time.Minute)
	n.checkRunning("web")
}

// checkOpenOperation checks that the record was on disk before the call.
func checkOpenOperation(t *testing.T, path, call string) {
	t.Helper()
	database, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	workloads, err := database.Workloads(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if operation := workloads[0].Record.Operation; operation == nil || !strings.EqualFold(string(operation.Action), call) {
		t.Fatalf("the saved operation is %+v, not %s", operation, call)
	}
}

// TestRandomFaults runs long random histories and checks the safety rules after each step.
func TestRandomFaults(t *testing.T) {
	seeds := uint64(150)
	if testing.Short() {
		seeds = 20
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { randomHistory(t, rand.New(rand.NewPCG(seed, 1))) })
		})
	}
}

func randomHistory(t *testing.T, random *rand.Rand) {
	n := newNode(t)
	defer func() { n.stop() }()
	faults := rand.New(rand.NewPCG(random.Uint64(), 2))
	n.runtime.Add(model.Instance{RuntimeID: "foreign", WorkloadID: "db", Authority: "other", Generation: 9, State: model.ObservedRunning})
	n.runtime.Add(model.Instance{RuntimeID: "unmanaged", WorkloadID: "", State: model.ObservedStopped})
	n.runtime.SetPlan(func(string) fake.Outcome {
		return fake.Outcome{
			Delay: time.Duration(faults.IntN(4000)) * time.Millisecond, Refuse: faults.IntN(6) == 0, LoseReply: faults.IntN(6) == 0,
		}
	})
	names := []string{"db", "web", "cache"}
	for _, name := range names {
		n.want(name, func(intent *model.Intent) {
			if name == "web" {
				intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
			}
			if name == "cache" {
				intent.Container.Ports = []model.Port{{Container: 80, Host: 8080, Protocol: "tcp"}}
			} else {
				intent.FreezeAfter, intent.StopAfter = model.Duration(20*time.Second), model.Duration(20*time.Second)
			}
		})
	}
	for range 60 {
		n.randomEvent(random, names[random.IntN(len(names))])
		time.Sleep(time.Duration(random.IntN(20000)) * time.Millisecond)
		n.checkRules()
	}

	// After the faults end, one retry must be enough for every workload.
	n.runtime.SetPlan(nil)
	n.runtime.DropEvents(false)
	n.store.ClearHold(context.Background(), model.ReasonMaintenance)
	time.Sleep(2 * time.Minute)
	for _, name := range names {
		n.runtime.Unpause(name)
		n.want(name, func(intent *model.Intent) {
			intent.Desired, intent.FreezeAfter, intent.StopAfter = model.DesiredRunning, 0, 0
		})
	}
	time.Sleep(2 * time.Minute)
	for _, name := range names {
		n.checkRunning(name)
	}
}

func (n *node) randomEvent(random *rand.Rand, name string) {
	switch random.IntN(18) {
	case 0:
		n.want(name, func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
	case 1:
		n.want(name, stopped)
	case 2:
		n.want(name, func(intent *model.Intent) { intent.Container.CPUs = random.Float64() })
	case 3, 4:
		n.runtime.Crash(name)
	case 5:
		n.runtime.Pause(name)
	case 6:
		n.runtime.Unpause(name)
	case 7:
		n.runtime.Vanish(name)
	case 8:
		n.kill()
		n.start()
	case 9:
		n.runtime.DropEvents(random.IntN(2) == 0)
	case 10:
		n.checkHold()
	case 11, 12:
		time.AfterFunc(time.Duration(random.IntN(60))*time.Second, n.engine.use(name))
	case 13:
		old := n.intents[name]
		if old.Generation > 1 {
			n.sendOldGeneration(name)
		}
	case 14, 15:
		n.reroute(name, fmt.Sprintf("%s-%d.local", name, random.IntN(1000)))
	case 16, 17:
		n.randomStill(random, name)
	}
}

// checkHold checks that no change starts while a maintenance hold is active.
func (n *node) checkHold() {
	n.t.Helper()
	n.waitForThaw() // the end of a backup thaws also during a hold
	if err := n.store.SetHold(context.Background(), model.ReasonMaintenance, "test"); err != nil {
		n.t.Fatal(err)
	}
	n.engine.Wake()
	time.Sleep(5 * time.Second) // calls that started before the hold may end
	before := len(n.runtime.Calls())
	time.Sleep(time.Minute)
	if after := len(n.runtime.Calls()); after != before {
		n.t.Fatalf("%d changes during the hold", after-before)
	}
	n.store.ClearHold(context.Background(), model.ReasonMaintenance)
	n.engine.Wake()
}

func (n *node) sendOldGeneration(name string) {
	n.t.Helper()
	current := n.intents[name]
	old := current
	old.Generation--
	n.intents[name] = old
	if err := n.accept(); err == nil {
		n.t.Fatal("the agent accepted a lower generation")
	}
	n.intents[name] = current
}
