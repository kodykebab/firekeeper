package engine

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

var existingID = strings.Repeat("e", 64)

func (n *node) addExisting(state model.ObservedState) {
	n.runtime.AddExisting(model.Instance{RuntimeID: existingID, WorkloadID: "web", State: state, RestartPolicy: "always", StartedAt: time.Now()})
}

func takeOver(intent *model.Intent) {
	intent.Container = &model.Container{Existing: &model.ExistingContainer{ID: existingID, RestartPolicy: "always"}}
}

func (n *node) wantExisting(state model.ObservedState, policy string) model.Instance {
	n.t.Helper()
	found := n.runtime.Of("web")
	if len(found) != 1 || found[0].RuntimeID != existingID || found[0].State != state || found[0].RestartPolicy != policy {
		n.t.Fatalf("want one %s container with the policy %s, got %+v", state, policy, found)
	}
	if violations := n.runtime.Violations(); len(violations) > 0 {
		n.t.Fatalf("violations: %v", violations)
	}
	return found[0]
}

func TestExistingContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.addExisting(model.ObservedRunning)
		n.want("web", takeOver)
		time.Sleep(time.Minute)
		first := n.wantExisting(model.ObservedRunning, "no")

		n.want("web", func(intent *model.Intent) { intent.Restart++ })
		time.Sleep(time.Minute)
		second := n.wantExisting(model.ObservedRunning, "no")
		if !second.StartedAt.After(first.StartedAt) {
			t.Error("the container did not restart")
		}
		n.runtime.Crash("web")
		time.Sleep(time.Minute)
		if third := n.wantExisting(model.ObservedRunning, "no"); !third.StartedAt.After(second.StartedAt) {
			t.Error("the container did not start after a crash")
		}
		n.want("web", stopped)
		time.Sleep(time.Minute)
		n.wantExisting(model.ObservedStopped, "no")
		n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(time.Minute)
		running := n.wantExisting(model.ObservedRunning, "no")

		n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
		time.Sleep(time.Minute)
		if left := n.wantExisting(model.ObservedRunning, "always"); !left.StartedAt.Equal(running.StartedAt) {
			t.Error("the end of the management restarted the container")
		}
	})
}

func TestExistingContainerIsNeverCreatedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", takeOver)
		time.Sleep(time.Minute)
		statuses, _ := n.engine.Statuses()
		if status := statuses["web"]; !status.Blocked || status.Reason != model.ReasonContainerMissing || len(n.runtime.Calls()) != 0 {
			t.Errorf("%+v, calls %v", status, n.runtime.Calls())
		}
	})
}

// TestExistingContainerFaults takes the container over and gives it back through random faults.
func TestExistingContainerFaults(t *testing.T) {
	for seed := range uint64(60) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { existingHistory(t, rand.New(rand.NewPCG(seed, 3))) })
		})
	}
}

func existingHistory(t *testing.T, random *rand.Rand) {
	n := newNode(t)
	defer func() { n.stop() }()
	faults := rand.New(rand.NewPCG(random.Uint64(), 4))
	n.addExisting(model.ObservedRunning)
	n.runtime.SetPlan(func(string) fake.Outcome {
		return fake.Outcome{Delay: time.Duration(faults.IntN(4000)) * time.Millisecond, Refuse: faults.IntN(6) == 0, LoseReply: faults.IntN(6) == 0}
	})
	n.want("web", takeOver)
	for range 30 {
		switch random.IntN(7) {
		case 0:
			n.want("web", stopped)
		case 1:
			n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		case 2:
			n.want("web", func(intent *model.Intent) { intent.Restart++ })
		case 3, 4:
			n.runtime.Crash("web")
		case 5:
			n.kill()
			n.start()
		case 6:
			n.checkHold()
		}
		time.Sleep(time.Duration(random.IntN(20000)) * time.Millisecond)
	}
	n.runtime.SetPlan(nil)
	n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
	time.Sleep(2 * time.Minute)
	n.wantExisting(model.ObservedRunning, "no")
	n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
	time.Sleep(2 * time.Minute)
	n.wantExisting(model.ObservedRunning, "always")
}

// TestReplacedContainer lets a new container take the place of an existing one. Both use the same data.
func TestReplacedContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.addExisting(model.ObservedRunning)
		n.want("web", takeOver)
		n.want("web", func(intent *model.Intent) { takeOver(intent); intent.Desired = model.DesiredStopped })
		time.Sleep(time.Minute)
		replacing := func(intent *model.Intent) {
			intent.Container = &model.Container{Image: "web:1", MemoryBytes: 1 << 20}
			intent.Desired, intent.Replaces = model.DesiredRunning, existingID
		}
		states := func() (old, current model.ObservedState) {
			for _, instance := range n.runtime.Of("web") {
				if instance.RuntimeID == existingID {
					old = instance.State
				} else {
					current = instance.State
				}
			}
			return old, current
		}
		want := func(step string, wantedOld, wantedCurrent model.ObservedState) {
			t.Helper()
			time.Sleep(time.Minute)
			if old, current := states(); old != wantedOld || current != wantedCurrent {
				t.Fatalf("%s: the old container is %s and the new one %s", step, old, current)
			}
		}
		n.want("web", replacing)
		want("the new one starts", model.ObservedStopped, model.ObservedRunning)
		n.runtime.Revive(existingID)
		want("somebody starts the old one", model.ObservedRunning, model.ObservedStopped)
		statuses, _ := n.engine.Statuses()
		if status := statuses["web"]; !status.Blocked || status.Reason != model.ReasonReplacedRuns {
			t.Errorf("the status is %+v", status)
		}
		n.runtime.Halt(existingID)
		want("the old one stops", model.ObservedStopped, model.ObservedRunning)
		n.want("web", func(intent *model.Intent) { replacing(intent); intent.Desired = model.DesiredRemoved })
		time.Sleep(time.Minute)
		n.want("web", func(intent *model.Intent) {
			takeOver(intent)
			intent.Desired, intent.Replaces = model.DesiredRunning, ""
		})
		time.Sleep(time.Minute)
		n.wantExisting(model.ObservedRunning, "no")
	})
}
