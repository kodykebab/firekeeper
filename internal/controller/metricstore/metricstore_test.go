package metricstore

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

const arch = "arch"

// noon is the start of an hour.
var noon = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

func at(offset time.Duration) time.Time { return noon.Add(offset) }

// history is a store on disk that the test can restart.
type history struct {
	*testing.T
	*Store
	path string
}

func newHistory(t *testing.T, start time.Time) *history {
	t.Helper()
	h := &history{T: t, path: filepath.Join(t.TempDir(), "metrics.db")}
	h.open(start)
	t.Cleanup(func() { h.database.Close() })
	return h
}

func (h *history) open(start time.Time) {
	h.Helper()
	store, err := Open(h.path, start)
	if err != nil {
		h.Fatal(err)
	}
	h.Store = store
}

// crash loses everything that is not saved.
func (h *history) crash(restart time.Time) {
	h.Helper()
	h.database.Close()
	h.open(restart)
}

func (h *history) must(err error) {
	h.Helper()
	if err != nil {
		h.Fatal(err)
	}
}

func frame(t *testing.T, value float64) []byte {
	t.Helper()
	content, err := metrics.Frame{
		metrics.Node: {"cpu.user": metrics.Value(value), "disk.free:/srv": metrics.Value(5), "swap.used": metrics.Missing(metrics.GapNotSupported)},
		"web":        {"cpu.use": metrics.Value(value)},
	}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func (h *history) minutes(from, to time.Duration, value float64) {
	h.Helper()
	for offset := from; offset < to; offset += time.Minute {
		h.must(h.AddMinute(arch, at(offset), at(to), frame(h.T, value)))
	}
}

func (h *history) points(step, from, to time.Duration, now time.Time, target, name string) []Point {
	h.Helper()
	result, err := h.Query(h.Context(), Request{NodeID: arch, Targets: []string{target}, Names: []string{name}, From: at(from), To: at(to), Step: step}, now)
	if err != nil || len(result) != 1 {
		h.Fatalf("got %d series, %v", len(result), err)
	}
	return result[0].Points
}

func (h *history) want(what string, points []Point, want ...any) {
	h.Helper()
	if len(points) != len(want) {
		h.Fatalf("%s: got %d points, want %d", what, len(points), len(want))
	}
	for index, point := range points {
		reading := metrics.Reading{}
		switch value := want[index].(type) {
		case metrics.Gap:
			reading = metrics.Missing(value)
		case int:
			reading = metrics.Value(float64(value))
		}
		if point.Reading != reading {
			h.Errorf("%s: point %d at %s is %+v, want %+v", what, index, point.At.Format(time.TimeOnly), point.Reading, reading)
		}
	}
}

func TestEveryGapHasItsReason(t *testing.T) {
	h := newHistory(t, noon)
	h.minutes(0, 2*time.Minute, 10)
	h.must(h.Save(t.Context(), at(2*time.Minute))) // the last moment of the first run
	h.crash(at(4 * time.Minute))
	h.AddSleep(arch, at(5*time.Minute), at(6*time.Minute), at(8*time.Minute))
	h.must(h.AddMinute(arch, at(7*time.Minute), at(8*time.Minute), frame(t, 30)))
	h.want("minutes", h.points(Minute, 0, 8*time.Minute, at(time.Hour), metrics.Node, "cpu.user"),
		10, 10, metrics.GapNotRecorded, metrics.GapNotRecorded, metrics.GapOffline, metrics.GapAsleep, metrics.GapOffline, 30)

	h.want("a metric without support", h.points(Minute, 0, time.Minute, at(time.Hour), metrics.Node, "swap.used"), metrics.GapNotSupported)
	h.want("a metric that the host never sent", h.points(Minute, 0, time.Minute, at(time.Hour), metrics.Node, "gpu.use"), metrics.GapNotSupported)
	h.want("a workload before it was observed", h.points(Minute, 0, time.Minute, at(time.Hour), "other", "cpu.use"), metrics.GapNotRecorded)
	h.want("an instance", h.points(Minute, 0, time.Minute, at(time.Hour), metrics.Node, "disk.free"), 5)
}

func TestLiveSamples(t *testing.T) {
	h := newHistory(t, noon)
	// The samples come a little early and late around the edges of the slots.
	for index, jitter := range []time.Duration{0, 20, -20, 30, -10, 0} {
		h.must(h.AddLive(arch, at(time.Duration(index+1)*TenSeconds+jitter*time.Millisecond), frame(t, 7)))
	}
	h.want("no false gap", h.points(TenSeconds, TenSeconds, time.Minute, at(time.Minute+TenSeconds), metrics.Node, "cpu.user"), 7, 7, 7, 7, 7)

	now := at(3 * time.Minute)
	h.want("a node that went away", h.points(TenSeconds, 70*time.Second, 90*time.Second, now, metrics.Node, "cpu.user"), metrics.GapOffline, metrics.GapOffline)
	h.Announce(arch, at(80*time.Second))
	h.want("an announced sleep", h.points(TenSeconds, 70*time.Second, 90*time.Second, now, metrics.Node, "cpu.user"), metrics.GapOffline, metrics.GapAsleep)
	h.must(h.AddLive(arch, at(2*time.Minute), frame(t, 8)))
	h.want("after the resume", h.points(TenSeconds, 100*time.Second, 140*time.Second, now, metrics.Node, "cpu.user"), metrics.GapAsleep, 8, 8, metrics.GapOffline)

	h.must(h.Save(t.Context(), now))
	h.crash(at(4 * time.Minute))
	h.want("the memory is gone", h.points(TenSeconds, 10*time.Second, 20*time.Second, at(5*time.Minute), metrics.Node, "cpu.user"), metrics.GapNotRecorded)
	h.want("the sleep is not", h.points(TenSeconds, 80*time.Second, 90*time.Second, at(5*time.Minute), metrics.Node, "cpu.user"), metrics.GapAsleep)
}

func TestLateMinutesReachTheirHour(t *testing.T) {
	h := newHistory(t, noon)
	h.minutes(0, 30*time.Minute, 10)
	h.must(h.Save(t.Context(), at(30*time.Minute)))
	h.want("half an hour", h.points(Hour, 0, time.Hour, at(2*time.Hour), metrics.Node, "cpu.user"), 10)

	// The agent sends what the controller missed, and repeats two minutes with other values.
	h.minutes(28*time.Minute, time.Hour, 40)
	h.want("before the save", h.points(Minute, 28*time.Minute, 31*time.Minute, at(2*time.Hour), metrics.Node, "cpu.user"), 10, 10, 40)
	h.must(h.Save(t.Context(), at(time.Hour)))
	h.want("the first average stays", h.points(Minute, 28*time.Minute, 31*time.Minute, at(2*time.Hour), metrics.Node, "cpu.user"), 10, 10, 40)
	h.want("the complete hour", h.points(Hour, 0, time.Hour, at(2*time.Hour), metrics.Node, "cpu.user"), 25)
}

func TestFailedSaveLosesNothing(t *testing.T) {
	h := newHistory(t, noon)
	h.minutes(0, time.Minute, 10)
	h.AddSleep(arch, at(2*time.Minute), at(3*time.Minute), at(4*time.Minute))
	if _, err := h.database.Exec("ALTER TABLE averages RENAME TO hidden"); err != nil {
		t.Fatal(err)
	}
	if h.Save(t.Context(), at(4*time.Minute)) == nil {
		t.Fatal("the save did not fail")
	}
	if _, err := h.database.Exec("ALTER TABLE hidden RENAME TO averages"); err != nil {
		t.Fatal(err)
	}
	h.must(h.Save(t.Context(), at(5*time.Minute)))
	h.crash(at(6 * time.Minute))
	h.want("after the second save", h.points(Minute, 0, 3*time.Minute, at(time.Hour), metrics.Node, "cpu.user"), 10, metrics.GapOffline, metrics.GapAsleep)
}

func TestRetention(t *testing.T) {
	h := newHistory(t, noon)
	h.minutes(0, time.Minute, 10)
	h.must(h.Save(t.Context(), at(time.Minute)))
	count := func() (minutes, hours int) {
		if err := h.database.QueryRow("SELECT count(*) FILTER (WHERE seconds = 60), count(*) FILTER (WHERE seconds = 3600) FROM averages").Scan(&minutes, &hours); err != nil {
			t.Fatal(err)
		}
		return minutes, hours
	}
	h.must(h.Save(t.Context(), at(8*24*time.Hour)))
	if minutes, hours := count(); minutes != 0 || hours != 1 {
		t.Errorf("after 8 days: %d minutes, %d hours", minutes, hours)
	}
	h.want("the reason", h.points(Minute, 0, time.Minute, at(8*24*time.Hour), metrics.Node, "cpu.user"), metrics.GapNotRecorded)
	h.must(h.Save(t.Context(), at(91*24*time.Hour)))
	if minutes, hours := count(); minutes != 0 || hours != 0 {
		t.Errorf("after 91 days: %d minutes, %d hours", minutes, hours)
	}
}

func TestLimits(t *testing.T) {
	h := newHistory(t, noon)
	now := at(time.Hour)
	for name, age := range map[string]time.Duration{"the future": -time.Minute, "too old": 26 * time.Hour} {
		if h.AddMinute(arch, now.Add(-age), now, frame(t, 1)) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if h.AddLive(arch, now, []byte("damaged")) == nil {
		t.Error("a damaged sample was accepted")
	}
	_, err := h.Query(t.Context(), Request{NodeID: arch, Targets: []string{""}, From: noon.Add(-30 * 24 * time.Hour), To: now, Step: Minute}, now)
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("a month of minutes: %v", err)
	}
}
