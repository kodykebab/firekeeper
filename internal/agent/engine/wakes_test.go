package engine

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// wakesOf returns the time of each wake of a workload.
func (n *node) wakesOf(name string) []time.Duration {
	var took []time.Duration
	for _, wake := range n.engine.Wakes(time.Time{}) {
		if wake.WorkloadID == name {
			took = append(took, wake.Took)
		}
	}
	return took
}

func (n *node) wantWakes(name string, count int) {
	n.t.Helper()
	took := n.wakesOf(name)
	if len(took) != count {
		n.t.Fatalf("%s has the wakes %v, want %d", name, took, count)
	}
	for _, one := range took {
		if one < 0 || one > 10*time.Second {
			n.t.Errorf("a wake of %s took %s", name, one)
		}
	}
}

// TestVisitorsShareOneWake counts a wake for each sleep, also when the workload stopped and starts again.
func TestVisitorsShareOneWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.want("web", rests)
		time.Sleep(5 * time.Minute)
		n.answers("web")
		n.wantWakes("web", 0) // it was awake

		for index, sleep := range []time.Duration{11 * time.Minute, 2 * time.Hour} {
			time.Sleep(sleep)
			if !n.engine.Asleep("web") {
				t.Fatal("it does not sleep")
			}
			var visitors sync.WaitGroup
			for range 50 {
				visitors.Go(func() {
					connection, err := n.engine.Dial(t.Context(), "web", 80)
					if err != nil {
						t.Error(err)
						return
					}
					connection.Close()
				})
			}
			visitors.Wait()
			time.Sleep(time.Second)
			if n.engine.Asleep("web") {
				t.Error("it still sleeps")
			}
			n.wantWakes("web", index+1)
		}
	})
}

// TestWakeWithoutConnection covers a dependency and a lease.
func TestWakeWithoutConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.want("db", rests)
		n.want("web", func(intent *model.Intent) {
			rests(intent)
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		})
		time.Sleep(24 * time.Hour)
		n.checkAtRest("web")
		n.checkAtRest("db")
		n.wantWakes("web", 0) // the way to the stop is no wake
		n.wantWakes("db", 0)
		n.answers("web")
		time.Sleep(time.Second)
		n.wantWakes("web", 1)
		n.wantWakes("db", 1)

		time.Sleep(24 * time.Hour)
		if err := n.store.SetLease(t.Context(), "db", "lease", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		n.engine.Wake()
		time.Sleep(10 * time.Second)
		n.checkRunning("db")
		n.wantWakes("db", 2)
		n.wantWakes("web", 1)
	})
}

// TestEndOfSleepWithoutWake covers a stop and a new version. Nobody waited for the workload.
func TestEndOfSleepWithoutWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.serve("web")
		n.want("web", freezes)
		time.Sleep(11 * time.Minute)
		n.want("web", func(intent *model.Intent) { freezes(intent); version("web:2")(intent) })
		time.Sleep(time.Minute)
		n.checkRunning("web")
		time.Sleep(11 * time.Minute)
		n.checkAsleep("web")
		n.want("web", stopped)
		time.Sleep(time.Minute)
		n.wantWakes("web", 0)
		if n.engine.Asleep("web") {
			t.Error("a stopped workload sleeps")
		}
	})
}
