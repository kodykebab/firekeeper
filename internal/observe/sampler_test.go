package observe

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for path, content := range files {
		path = filepath.Join(root, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

const group = "/sys/fs/cgroup/machine/c1/"

func hostFiles() map[string]string {
	return map[string]string{
		"/proc/stat":                   "cpu  1000 0 500 8000 100 0 0 0 0 0\ncpu0 500 0 250 4000 50 0 0 0 0 0\ncpu1 500 0 250 4000 50 0 0 0 0 0\nintr 5\n",
		"/proc/loadavg":                "0.52 0.40 0.30 1/200 999\n",
		"/proc/meminfo":                "MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 600 kB\nBuffers: 10 kB\nCached: 90 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n",
		"/proc/pressure/cpu":           "some avg10=0.00 avg60=0.00 avg300=0.00 total=1000000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"/sys/block/sda/stat":          "10 0 100 5 20 0 200 5 0 1000 10",
		"/sys/block/sda/device/x":      "",
		"/sys/block/dm-0/stat":         "10 0 100 5 20 0 200 5 0 1000 10",
		"/sys/class/net/eth0/device/x": "", "/sys/class/net/docker0/x": "",
		"/proc/net/dev": "Inter-| Receive | Transmit\n face |bytes\n  eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0\ndocker0: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0\n",
		"/proc/mounts":  "/dev/sda1 / ext4 rw 0 0\ntmpfs /run tmpfs rw 0 0\n",

		"/proc/7/cgroup":              "0::/machine/c1\n",
		"/proc/7/net/dev":             "    lo: 5 0 0 0 0 0 0 0 5 0 0 0 0 0 0 0\n  eth0: 100 0 0 0 0 0 0 0 200 0 0 0 0 0 0 0\n",
		group + "cpu.stat":            "usage_usec 1000000\nthrottled_usec 0\n",
		group + "memory.current":      "4096\n",
		group + "memory.events":       "oom 1\noom_kill 1\n",
		group + "io.stat":             "8:0 rbytes=100 wbytes=1000 rios=1 wios=1\n253:0 rbytes=100 wbytes=1000 rios=1 wios=1\n",
		"/sys/dev/block/8:0/device/x": "", "/sys/dev/block/253:0/x": "",
	}
}

func newSampler(t *testing.T) (*sampler, string) {
	root := t.TempDir()
	write(t, root, hostFiles())
	return &sampler{host: host{root}}, root
}

func want(t *testing.T, set metrics.Set, name string, reading metrics.Reading) {
	t.Helper()
	got := set[name]
	if got.Gap != reading.Gap || math.Abs(got.Value-reading.Value) > 1e-6*max(1, reading.Value) {
		t.Errorf("%s: got %+v, want %+v", name, got, reading)
	}
}

func TestRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, root := newSampler(t)
		targets := []Target{{ID: "w", Running: true, ProcessID: 7}, {ID: "off"}, {ID: "gone", Running: true, ProcessID: 8}}
		first := s.sample(t.Context(), targets)
		want(t, first[metrics.Node], "cpu.user", metrics.Missing(metrics.GapNewBaseline))
		want(t, first[metrics.Node], "memory.used", metrics.Value(400*1024))
		want(t, first[metrics.Node], "swap.used", metrics.Missing(metrics.GapNotSupported))
		want(t, first[metrics.Node], "pressure.memory", metrics.Missing(metrics.GapNotSupported))
		want(t, first["w"], "memory.kills", metrics.Value(1))
		want(t, first["w"], "memory.peak", metrics.Missing(metrics.GapNotSupported))
		want(t, first["off"], "cpu.use", metrics.Missing(metrics.GapNotRunning))
		want(t, first["gone"], "memory.used", metrics.Missing(metrics.GapReadFailed))

		time.Sleep(10 * time.Second)
		write(t, root, map[string]string{
			"/proc/stat":           "cpu  2000 0 500 8900 200 0 0 0 0 0\ncpu0 1500 0 250 4000 50 0 0 0 0 0\ncpu1 500 0 250 4900 150 0 0 0 0 0\n",
			"/proc/pressure/cpu":   "some avg10=0.00 avg60=0.00 avg300=0.00 total=2000000\n",
			"/sys/block/sda/stat":  "20 0 300 5 30 0 600 5 0 6000 10",
			"/proc/net/dev":        "  eth0: 2000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0\ndocker0: 99000 1 0 0 0 0 0 0 99000 1 0 0 0 0 0 0\n",
			"/proc/7/net/dev":      "  eth0: 50 0 0 0 0 0 0 0 1200 0 0 0 0 0 0 0\n",
			group + "cpu.stat":     "usage_usec 6000000\nthrottled_usec 1000000\n",
			group + "io.stat":      "8:0 rbytes=100 wbytes=2000 rios=1 wios=1\n253:0 rbytes=100 wbytes=2000 rios=1 wios=1\n",
			group + "pids.current": "3\n",
		})
		second := s.sample(t.Context(), targets)
		node, workload := second[metrics.Node], second["w"]
		want(t, node, "cpu.user", metrics.Value(50))
		want(t, node, "cpu.core:0", metrics.Value(100))
		want(t, node, "cpu.core:1", metrics.Value(0))
		want(t, node, "cpu.iowait", metrics.Value(5))
		want(t, node, "pressure.cpu", metrics.Value(10))
		want(t, node, "disk.write", metrics.Value(400*512/10))
		want(t, node, "disk.busy:sda", metrics.Value(50))
		want(t, node, "network.receive", metrics.Value(100))
		want(t, node, "network.transmit", metrics.Value(300))
		want(t, workload, "cpu.use", metrics.Value(50))
		want(t, workload, "cpu.throttled", metrics.Value(10))
		want(t, workload, "disk.write", metrics.Value(100))
		want(t, workload, "network.receive", metrics.Missing(metrics.GapNewBaseline)) // the counter went back
		want(t, workload, "network.transmit", metrics.Value(100))

		// A restarted container starts with new counters, also when they are already higher.
		time.Sleep(10 * time.Second)
		targets[0].StartedAt = time.Now()
		want(t, s.sample(t.Context(), targets)["w"], "cpu.use", metrics.Missing(metrics.GapNewBaseline))
		// A long pause of the agent hides what happened in between.
		time.Sleep(time.Minute)
		want(t, s.sample(t.Context(), targets)["w"], "cpu.use", metrics.Missing(metrics.GapNewBaseline))
	})
}

func TestHostNetworkHasNoOwnTraffic(t *testing.T) {
	s, _ := newSampler(t)
	target := Target{ID: "w", Running: true, ProcessID: 7, HostNetwork: true}
	want(t, s.sample(t.Context(), []Target{target})["w"], "network.receive", metrics.Missing(metrics.GapNotSupported))
}

func TestGPU(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"/sys/class/drm/card0/device/vendor": "0x1002\n", "/sys/class/drm/card0/device/gpu_busy_percent": "42\n",
		"/sys/class/drm/card0/device/hwmon/hwmon3/temp1_input": "51000\n",
		"/sys/class/drm/card1/device/vendor":                   "0x10de\n", "/sys/class/drm/card1/device/power/runtime_status": "active\n",
	})
	asked := 0
	g := gpus{query: func(context.Context) (string, error) {
		asked++
		return "0, 7, 512, 40, [N/A]\n", nil
	}}
	set := metrics.Set{}
	g.read(t.Context(), host{root}, set)
	want(t, set, "gpu.use:card0", metrics.Value(42))
	want(t, set, "gpu.temperature:card0", metrics.Value(51))
	want(t, set, "gpu.memory:nvidia0", metrics.Value(512<<20))
	want(t, set, "gpu.power:nvidia0", metrics.Missing(metrics.GapNotSupported))
	write(t, root, map[string]string{"/sys/class/drm/card1/device/power/runtime_status": "suspended\n"})
	g.read(t.Context(), host{root}, set)
	if want(t, set, "gpu.use:nvidia", metrics.Missing(metrics.GapAsleep)); asked != 1 {
		t.Error("the sample woke a sleeping card")
	}
}

func TestHistory(t *testing.T) {
	o := New(Options{Log: slog.New(slog.DiscardHandler)})
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	record := func(from, to int, value float64) {
		o.record(start.Add(time.Duration(from)*time.Second), start.Add(time.Duration(to)*time.Second), metrics.Frame{"": {"cpu.user": metrics.Value(value)}})
	}
	record(0, 0, 10)
	record(0, 30, 20)
	record(30, 60, 99)
	minutes, _ := o.History(time.Time{})
	if len(minutes) != 1 || !minutes[0].At.Equal(start) {
		t.Fatalf("minutes: %v", minutes)
	}
	frame, err := metrics.Decode(minutes[0].Content)
	if err != nil {
		t.Fatal(err)
	}
	want(t, frame[""], "cpu.user", metrics.Value(15))
	if minutes, _ := o.History(start.Add(time.Minute)); len(minutes) != 0 {
		t.Error("the controller gets a minute again that it already has")
	}
	for minute := range 24*60 + 50 {
		record(60*minute+60, 60*minute+120, 1)
	}
	if minutes, _ := o.History(time.Time{}); len(minutes) != minutesKept {
		t.Errorf("%d minutes are kept", len(minutes))
	}
}

func TestSleepTime(t *testing.T) {
	s, _ := newSampler(t)
	frame := s.sample(t.Context(), []Target{
		{ID: "frozen", Running: true, ProcessID: 7, Idles: true, Asleep: true}, {ID: "rests", Idles: true, Asleep: true},
		{ID: "awake", Running: true, ProcessID: 7, Idles: true}, {ID: "crashed", Idles: true}, {ID: "always", Running: true, ProcessID: 7},
	})
	for id, seconds := range map[string][2]float64{"frozen": {10, 0}, "rests": {10, 0}, "awake": {0, 10}, "crashed": {0, 0}} {
		want(t, frame[id], metrics.Asleep, metrics.Value(seconds[0]))
		want(t, frame[id], metrics.Awake, metrics.Value(seconds[1]))
	}
	if _, found := frame["always"][metrics.Asleep]; found {
		t.Error("a workload without idle has a time asleep")
	}
}

type hangingDomains struct{ Domains }

func (hangingDomains) Counters(ctx context.Context, _ string) (DomainCounters, error) {
	<-ctx.Done()
	return DomainCounters{}, ctx.Err()
}

func TestLibvirtHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := newSampler(t)
		s.domains = hangingDomains{}
		started := time.Now()
		frame := s.sample(t.Context(), []Target{{ID: "a", Running: true, DomainUUID: "1"}, {ID: "b", Running: true, DomainUUID: "2"}, {ID: "c", Running: true, ProcessID: 7}})
		if took := time.Since(started); took >= metrics.Interval {
			t.Errorf("a sample took %s", took)
		}
		want(t, frame["a"], "cpu.use", metrics.Missing(metrics.GapReadFailed))
		want(t, frame["c"], "memory.used", metrics.Value(4096))
	})
}
