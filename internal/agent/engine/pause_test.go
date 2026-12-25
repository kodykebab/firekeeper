package engine

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// TestSleepDuringAScan covers a host that sleeps between the scan and the change.
func TestSleepDuringAScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		n.want("web", keep)
		time.Sleep(time.Minute)
		n.checkRunning("web")

		var calls []string
		slept := false
		n.runtime.Plan = func(call string) fake.Outcome {
			calls = append(calls, call)
			crashed := n.status("web").State != model.ObservedRunning
			if call == "list" && !slept && !crashed {
				slept = true
				n.engine.Pause(model.ReasonHostSleeping)
				n.engine.Resume()
			}
			return fake.Outcome{}
		}
		n.runtime.Crash("web")
		time.Sleep(time.Minute)
		n.checkRunning("web")
		if start := slices.Index(calls, "start"); !slept || start < 2 || calls[0] != "list" || calls[1] != "list" {
			t.Errorf("the change used the scan from before the sleep: %v", calls)
		}
		n.stop()
	})
}

// TestOldScanAllowsNoChange covers a host that slept without a signal.
func TestOldScanAllowsNoChange(t *testing.T) {
	engine := New(Options{})
	if engine.outdated(observation{at: time.Now()}) {
		t.Error("a new scan is outdated")
	}
	// The monotonic clock stopped, so only the wall clock shows the sleep.
	if !engine.outdated(observation{at: time.Now().Round(0).Add(-time.Hour)}) {
		t.Error("a scan from before the sleep allows a change")
	}
}
