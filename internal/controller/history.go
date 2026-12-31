package controller

import (
	"fmt"
	"slices"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// trend compares two adjacent days. Missing hours do not count as zero.
type trend struct {
	samples []float64
	sums    [2]float64
	hours   [2]int
}

func (t *trend) add(value float64, age time.Duration) {
	if value < 0 || age < 0 || age >= usagePeriod {
		return
	}
	t.samples = append(t.samples, value)
	day := int(age / (24 * time.Hour))
	if day < 2 {
		t.sums[day] += value
		t.hours[day]++
	}
}

func (t trend) describe(unit string) string {
	n := len(t.samples)
	if n == 0 {
		return "No samples"
	}
	slices.Sort(t.samples)
	confidence := "limited"
	if n >= 144 {
		confidence = "high"
	} else if n >= recordedHours {
		confidence = "moderate"
	}
	text := fmt.Sprintf("%d hours, %s coverage. P95 %.1f%s, peak %.1f%s.", n, confidence, t.samples[(95*n-1)/100], unit, t.samples[n-1], unit)
	if n >= recordedHours && t.hours[0] >= 18 && t.hours[1] >= 18 {
		recent, previous := t.sums[0]/float64(t.hours[0]), t.sums[1]/float64(t.hours[1])
		text += fmt.Sprintf(" Daily mean %.1f to %.1f%s. Next day about %.1f%s.", previous, recent, unit, max(0, 2*recent-previous), unit)
	}
	return text
}

func usageHistory(node string, intent model.Intent, hours []hourOfUse, changed, now time.Time) *pb.UsageHistory {
	var memory, cpu trend
	var peak float64
	var pressure, throttled int
	end := now.Truncate(time.Hour)
	for _, h := range hours {
		if h.start.Before(changed) || !h.start.Before(end) || h.start.Before(end.Add(-usagePeriod)) {
			continue
		}
		age := end.Sub(h.start) - time.Hour
		memory.add(h.usedBytes/mebibyte, age)
		cpu.add(h.cpuPercent, age)
		peak = max(peak, h.peakBytes)
		if h.throttledPercent >= 0 {
			pressure++
			if h.throttledPercent >= throttledPercent {
				throttled++
			}
		}
	}
	text := memory.describe(" MiB")
	if peak > 0 {
		text += fmt.Sprintf(" Highest recorded use %.1f MiB.", peak/mebibyte)
	}
	detail := "No throttling readings"
	if pressure > 0 {
		detail = fmt.Sprintf("CPU throttled at least %.0f%% in %d of %d hours.", throttledPercent, throttled, pressure)
	}
	return &pb.UsageHistory{Node: node, WorkloadId: intent.WorkloadID, Workload: intent.Stack + "/" + intent.Name, Memory: text, Cpu: cpu.describe("%"), Pressure: detail}
}
