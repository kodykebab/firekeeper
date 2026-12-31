package metricstore

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

func (h *history) wake(id string, offset, took time.Duration) {
	h.Helper()
	h.must(h.AddWake(arch, Wake{ID: id, WorkloadID: "web", At: at(offset), Took: took}, at(offset)))
}

func (h *history) wantIdle(from time.Time, asleep, awake time.Duration, wakes int) Idle {
	h.Helper()
	all, err := h.Idle(h.Context(), arch, from)
	h.must(err)
	idle := all["web"]
	if idle.Asleep != asleep || idle.Awake != awake || len(idle.Wakes) != wakes {
		h.Fatalf("got %+v, want %s asleep, %s awake and %d wakes", idle, asleep, awake, wakes)
	}
	return idle
}

func (h *history) sleepMinutes(from, to time.Duration, asleep, awake float64) {
	h.Helper()
	content, err := metrics.Frame{"web": {metrics.Asleep: metrics.Value(asleep), metrics.Awake: metrics.Value(awake)}}.Encode()
	h.must(err)
	for offset := from; offset < to; offset += time.Minute {
		h.must(h.AddMinute(arch, at(offset), at(to), content))
	}
}

func TestIdle(t *testing.T) {
	h := newHistory(t, noon)
	h.sleepMinutes(0, 90*time.Minute, 60, 0)
	h.sleepMinutes(90*time.Minute, 2*time.Hour, 20, 40)
	for index := range 20 { // 100 ms to 2 s, the longest first
		h.wake(string(rune('a'+index)), time.Hour+time.Minute, time.Duration(20-index)*100*time.Millisecond)
	}
	h.wantIdle(noon, 0, 0, 20) // the wakes count at once, the minutes after the save
	h.must(h.Save(t.Context(), at(2*time.Hour)))
	h.wake("a", time.Hour+time.Minute, 2*time.Second) // the agent repeats it
	h.wake("z", 2*time.Hour, 2*time.Second)
	idle := h.wantIdle(noon, 100*time.Minute, 20*time.Minute, 21)
	if half, most := idle.Percentile(50), idle.Percentile(95); half != 1100*time.Millisecond || most != 2*time.Second {
		t.Errorf("half of the wakes within %s, most within %s", half, most)
	}
	h.wantIdle(at(time.Minute), 40*time.Minute, 20*time.Minute, 21) // whole hours only
	h.must(h.Save(t.Context(), at(2*time.Hour)))
	h.crash(at(3 * time.Hour))
	h.wantIdle(noon, 100*time.Minute, 20*time.Minute, 21)
	h.must(h.Save(t.Context(), at(91*24*time.Hour)))
	h.wantIdle(noon, 0, 0, 0)
}

func TestWakeLimits(t *testing.T) {
	h := newHistory(t, noon)
	for name, wake := range map[string]Wake{
		"future":  {ID: "a", WorkloadID: "web", At: at(time.Minute)},
		"old":     {ID: "a", WorkloadID: "web", At: at(-26 * time.Hour)},
		"no ID":   {WorkloadID: "web", At: noon},
		"long ID": {ID: string(make([]byte, 37)), WorkloadID: "web", At: noon},
		"no time": {ID: "a", WorkloadID: "web", At: noon, Took: -time.Second},
	} {
		if h.AddWake(arch, wake, noon) == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if (Idle{Wakes: []time.Duration{time.Second}}).Percentile(50) != time.Second {
		t.Error("one wake has no percentile")
	}
}

func TestPowerHistory(t *testing.T) {
	h := newHistory(t, at(0))
	now := at(6 * time.Hour)
	h.AddSleep(arch, at(-time.Hour), at(time.Hour/2), now)
	h.AddSleep(arch, at(2*time.Hour), at(3*time.Hour), now)
	h.AddSleep(arch, at(2*time.Hour), at(3*time.Hour), now)
	h.Announce(arch, at(5*time.Hour))
	h.wake("first", time.Hour/2+time.Second, time.Second)
	h.wake("duplicate", time.Hour/2+2*time.Second, time.Second)
	h.wake("next", 3*time.Hour+time.Second, 2*time.Second)
	h.wake("late", 4*time.Hour, 5*time.Second)
	h.must(h.Save(h.Context(), now))
	h.crash(now.Add(time.Minute))
	p := h.PowerSince(arch, at(0), now, []time.Time{at(0), at(time.Hour), at(3 * time.Hour)})
	idle := h.wantIdle(at(0), 0, 0, 4)
	if p.Asleep != 150*time.Minute || p.Awake != 150*time.Minute || len(p.Resumes) != 2 || p.NearResumes(idle) != 2 {
		t.Fatalf("history after restart: %+v, %+v", p, idle)
	}
}
