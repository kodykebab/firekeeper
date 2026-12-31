package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

var monday = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func hoursOf(count int, hour hourOfUse) []hourOfUse {
	hours := make([]hourOfUse, count)
	for index := range hours {
		hours[index] = hour
		hours[index].start = monday.Add(time.Duration(index) * time.Hour)
	}
	return hours
}

func changesOf(found []suggestion) (changes string) {
	for _, one := range found {
		changes += one.change + ";"
	}
	return changes
}

func TestSuggestLimits(t *testing.T) {
	calm := hourOfUse{peakBytes: 100 * mebibyte}
	killedOnMonday := hoursOf(100, calm)
	killedOnMonday[3].kills = 2
	oncePeaked := hoursOf(100, calm)
	oncePeaked[50].peakBytes = 700 * mebibyte
	busy := hoursOf(100, calm)
	for index := range 6 {
		busy[index*10].throttledPercent = 40
	}
	tests := map[string]struct {
		hours     []hourOfUse
		changedAt time.Time
		cpus      float64
		want      string
	}{
		"far too much":              {hours: hoursOf(100, calm), want: "container.memory: 160Mi;"},
		"not enough hours":          {hours: hoursOf(71, calm)},
		"changed a day ago":         {hours: hoursOf(100, calm), changedAt: monday.Add(76 * time.Hour)},
		"needed once":               {hours: oncePeaked},
		"no value":                  {hours: hoursOf(100, hourOfUse{peakBytes: -1, kills: -1, throttledPercent: -1}), cpus: 1},
		"killed":                    {hours: killedOnMonday, want: "container.memory: 2048Mi;"},
		"killed before the change":  {hours: killedOnMonday, changedAt: monday.Add(3*time.Hour + time.Minute), want: "container.memory: 160Mi;"},
		"slowed down":               {hours: busy, cpus: 0.5, want: "container.memory: 160Mi;container.cpus: 1;"},
		"slowed down by other work": {hours: busy, want: "container.memory: 160Mi;"},
	}
	for name, test := range tests {
		intent := model.Intent{Container: &model.Container{MemoryBytes: 1024 * mebibyte, CPUs: test.cpus}}
		if got := changesOf(suggestLimits(intent, test.hours, test.changedAt, false, 50)); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	small := model.Intent{Container: &model.Container{MemoryBytes: 192 * mebibyte}}
	if found := suggestLimits(small, hoursOf(100, hourOfUse{peakBytes: mebibyte}), time.Time{}, false, 50); len(found) > 0 {
		t.Errorf("a small limit: %v", found)
	}

	// A saving suggestion names the peak that it does not cover.
	large := model.Intent{Container: &model.Container{MemoryBytes: 1024 * mebibyte}}
	peaks := hoursOf(100, hourOfUse{usedBytes: 100 * mebibyte, peakBytes: 700 * mebibyte})
	if found := suggestLimits(large, peaks, time.Time{}, true, 50); changesOf(found) != "container.memory: 160Mi;" || !strings.Contains(found[0].text, "needed 700 MiB") {
		t.Errorf("a saving suggestion: %v", found)
	}
	if found := suggestLimits(large, hoursOf(100, hourOfUse{usedBytes: 100 * mebibyte, peakBytes: 120 * mebibyte}), time.Time{}, true, 50); len(found) != 1 || strings.Contains(found[0].text, "needed") {
		t.Errorf("a saving suggestion that covers the peak: %v", found)
	}
}

func TestSuggestIdle(t *testing.T) {
	wakes := func(count int, took time.Duration) (all []time.Duration) {
		for range count {
			all = append(all, took)
		}
		return all
	}
	const day = 24 * time.Hour
	freezes, stops := model.Intent{FreezeAfter: model.Duration(15 * time.Minute)}, model.Intent{FreezeAfter: model.Duration(15 * time.Minute), StopAfter: model.Duration(time.Hour)}
	tests := map[string]struct {
		intent    model.Intent
		idle      metricstore.Idle
		unchanged time.Duration
		want      string
	}{
		"unused":                  {freezes, metricstore.Idle{Asleep: 14 * day}, 20 * day, "idle.stop_after: 1h;"},
		"unused and stopped":      {stops, metricstore.Idle{Asleep: 14 * day}, 20 * day, ""},
		"unused, but new":         {freezes, metricstore.Idle{Asleep: 14 * day}, 5 * day, ""},
		"unused, but little data": {freezes, metricstore.Idle{Asleep: 5 * day}, 20 * day, ""},
		"used once":               {freezes, metricstore.Idle{Asleep: 14 * day, Wakes: wakes(1, time.Millisecond)}, 20 * day, ""},
		"many fast wakes":         {freezes, metricstore.Idle{Asleep: 10 * day, Wakes: wakes(900, 20*time.Millisecond)}, 20 * day, ""},
		"many slow wakes":         {freezes, metricstore.Idle{Asleep: 10 * day, Wakes: wakes(900, 3*time.Second)}, 20 * day, "idle.freeze_after: 30m;"},
		"many slow starts":        {stops, metricstore.Idle{Asleep: 10 * day, Wakes: wakes(900, 3*time.Second)}, 20 * day, "idle.stop_after: 2h;"},
		"never sleeps":            {model.Intent{}, metricstore.Idle{}, 20 * day, ""},
	}
	for name, test := range tests {
		if got := changesOf(suggestIdle(test.intent, test.idle, test.unchanged)); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestSuggestDisks(t *testing.T) {
	const gibibyte = 1 << 30
	disk := func(count int, free, lostPerDay float64) (samples []freeSpace) {
		for hour := range count {
			samples = append(samples, freeSpace{monday.Add(time.Duration(hour) * time.Hour), free - lostPerDay*float64(hour)/24, 100 * gibibyte})
		}
		return samples
	}
	found := suggestDisks(map[string][]freeSpace{
		"/":      disk(168, 27*gibibyte, 2*gibibyte), // 13 GiB are left
		"/slow":  disk(168, 90*gibibyte, 1*gibibyte),
		"/short": disk(30, 27*gibibyte, 2*gibibyte),
		"/noise": disk(168, 1*gibibyte, 0.05*gibibyte),
		"/grows": disk(168, 10*gibibyte, -1*gibibyte),
	})
	if len(found) != 1 || found[0].text != "The disk of / is full in about 7 days, if it goes on like this week." {
		t.Errorf("the forecasts are %v", found)
	}
}

func TestUsageReadsFrames(t *testing.T) {
	usage := nodeUsage{workloads: map[string][]hourOfUse{}, disks: map[string][]freeSpace{}}
	usage.add(monday, metrics.Frame{
		metrics.Node: {"disk.free:/srv": metrics.Value(5), "disk.total:/srv": metrics.Value(9), "disk.free:/gone": metrics.Missing(metrics.GapReadFailed), "cpu.user": metrics.Value(1)},
		"w-1":        {"memory.used": metrics.Value(3), "memory.peak": metrics.Value(7), "memory.kills": metrics.Missing(metrics.GapNotSupported)},
	})
	if got := usage.workloads["w-1"]; len(got) != 1 || got[0] != (hourOfUse{monday, 3, 7, -1, -1, -1}) {
		t.Errorf("the workload used %v", got)
	}
	if got := usage.disks; len(got) != 1 || got["/srv"][0] != (freeSpace{monday, 5, 9}) {
		t.Errorf("the disks are %v", got)
	}
}
