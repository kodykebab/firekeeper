package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestUsageHistory(t *testing.T) {
	hours := hoursOf(100, hourOfUse{usedBytes: 100 * mebibyte, peakBytes: 124 * mebibyte, cpuPercent: 4})
	end := monday.Add(100 * time.Hour)
	hours[0].usedBytes = 900 * mebibyte
	for i := 76; i < 100; i++ {
		hours[i].usedBytes = 120 * mebibyte
		hours[i].cpuPercent = 6
	}
	h := usageHistory("a", model.Intent{}, hours, monday.Add(time.Hour), end)
	if !strings.Contains(h.GetMemory(), "P95 120.0 MiB") || !strings.Contains(h.GetMemory(), "about 140.0 MiB") || strings.Contains(h.GetMemory(), "900") || !strings.Contains(h.GetCpu(), "about 8.0%") {
		t.Fatal(h)
	}
	for i := 76; i < 84; i++ {
		hours[i].usedBytes = -1
	}
	h = usageHistory("a", model.Intent{}, hours, monday.Add(time.Hour), end)
	if strings.Contains(h.GetMemory(), "Next day") || !strings.Contains(h.GetMemory(), "91 hours") {
		t.Fatal(h)
	}
}

func TestSuggestionGaps(t *testing.T) {
	intent := model.Intent{Container: &model.Container{MemoryBytes: 1 << 30, CPUs: 1}}
	hours := hoursOf(90, hourOfUse{usedBytes: -1, peakBytes: 100 * mebibyte, throttledPercent: -1})
	for i := 0; i < 10; i++ {
		hours[i].throttledPercent = 100
	}
	if x := suggestLimits(intent, hours, monday, true, 50); len(x) > 0 {
		t.Fatal(x)
	}
	if x := changesOf(suggestLimits(intent, hours, monday, false, 100)); x != "container.memory: 224Mi;" {
		t.Fatal(x)
	}
}
