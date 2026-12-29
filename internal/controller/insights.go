package controller

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	mebibyte = 1 << 20
	// recordedHours is how much a suggestion needs to know. Fewer hours say nothing about a week.
	recordedHours     = 72
	memoryStepBytes   = 32 * mebibyte
	smallestLimit     = 128 * mebibyte
	throttledPercent  = 20.0
	slowWake          = time.Second
	manyWakesPerDay   = 24
	forecastDays      = 30
	smallestDiskShare = 0.01 // of the disk each week, because less is only noise
)

// suggestion is a change that the user can make.
type suggestion struct {
	kind pb.InsightKind
	text string
	// change is what the manifest needs, or empty.
	change string
}

// ListInsights suggests changes and makes none.
func (s metricsService) ListInsights(ctx context.Context, _ *connect.Request[pb.ListInsightsRequest]) (*connect.Response[pb.ListInsightsResponse], error) {
	type candidate struct {
		store.Workload
		changedAt time.Time
	}
	workloads := map[string][]candidate{} // by node ID
	var nodes []store.Node
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		if nodes, err = tx.Nodes(); err != nil {
			return err
		}
		all, err := tx.Workloads("")
		if err != nil {
			return err
		}
		for _, workload := range all {
			if !workload.Intent.IsService() || !callerOf(ctx).can(store.RoleViewer, workload.NodeID, workload.Intent.Stack) {
				continue
			}
			changedAt, err := tx.ChangedAt(workload.Intent)
			if err != nil {
				return err
			}
			workloads[workload.NodeID] = append(workloads[workload.NodeID], candidate{workload, changedAt})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	response, now := &pb.ListInsightsResponse{}, time.Now()
	for _, node := range nodes {
		seesNode := callerOf(ctx).can(store.RoleViewer, node.ID, "")
		if !seesNode && len(workloads[node.ID]) == 0 {
			continue
		}
		usage, err := s.usageOf(ctx, node.ID, now)
		if err != nil {
			return nil, err
		}
		if seesNode {
			for _, found := range suggestDisks(usage.disks) {
				response.Insights = append(response.Insights, &pb.Insight{Kind: found.kind, Node: node.Name, Text: found.text})
			}
		}
		for _, workload := range workloads[node.ID] {
			intent := workload.Intent
			found := append(suggestLimits(intent, usage.workloads[intent.WorkloadID], workload.changedAt), suggestIdle(intent, usage.idle[intent.WorkloadID], now.Sub(workload.changedAt))...)
			for _, one := range found {
				response.Insights = append(response.Insights, &pb.Insight{
					Kind: one.kind, Node: node.Name, Stack: intent.Stack, Workload: intent.Name, WorkloadId: intent.WorkloadID, Text: one.text, Change: one.change,
				})
			}
		}
	}
	slices.SortStableFunc(response.Insights, func(a, b *pb.Insight) int { return cmp.Compare(a.GetKind(), b.GetKind()) })
	return connect.NewResponse(response), nil
}

// suggestLimits looks only at whole hours with the present limits.
func suggestLimits(intent model.Intent, hours []hourOfUse, changedAt time.Time) []suggestion {
	var found []suggestion
	var peak, kills float64
	var measured, throttled int
	for _, hour := range hours {
		if hour.start.Before(changedAt) {
			continue
		}
		kills = max(kills, hour.kills)
		if hour.peakBytes >= 0 {
			measured++
			peak = max(peak, hour.peakBytes)
		}
		if hour.throttledPercent >= throttledPercent {
			throttled++
		}
	}
	limit := intent.Container.MemoryBytes
	// The peak has the file cache too, so the app itself needs less.
	enough := max(smallestLimit, (int64(peak*1.5)+memoryStepBytes-1)/memoryStepBytes*memoryStepBytes)
	switch {
	case kills > 0:
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_MORE_MEMORY,
			fmt.Sprintf("The system ended a process because %d MiB of memory are too little.", limit/mebibyte), fmt.Sprintf("container.memory: %dMi", 2*limit/mebibyte)})
	case measured >= recordedHours && enough <= limit/2:
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_LESS_MEMORY,
			fmt.Sprintf("It never used more than %d MiB of its %d MiB of memory in %d days.", int64(peak)/mebibyte, limit/mebibyte, measured/24), fmt.Sprintf("container.memory: %dMi", enough/mebibyte)})
	}
	if processors := intent.Container.CPUs; processors > 0 && measured >= recordedHours && throttled*20 >= measured {
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_MORE_PROCESSOR,
			fmt.Sprintf("Its limit of %g CPUs slowed it down in %d of %d hours.", processors, throttled, measured), fmt.Sprintf("container.cpus: %g", 2*processors)})
	}
	return found
}

// suggestIdle looks at a workload that sleeps when nobody uses it.
func suggestIdle(intent model.Intent, idle metricstore.Idle, unchanged time.Duration) []suggestion {
	recorded := idle.Asleep + idle.Awake
	if intent.FreezeAfter == 0 || recorded < recordedHours*time.Hour || unchanged < unusedPeriod {
		return nil
	}
	if len(idle.Wakes) == 0 && intent.StopAfter == 0 && recorded >= unusedPeriod*3/4 && idle.Awake < recorded/50 {
		return []suggestion{{pb.InsightKind_INSIGHT_KIND_UNUSED,
			fmt.Sprintf("Nobody used it in %d days. It sleeps, but keeps its memory.", int(recorded.Hours()/24)), "idle.stop_after: 1h"}}
	}
	if wakesPerDay := float64(len(idle.Wakes)) / (recorded.Hours() / 24); wakesPerDay >= manyWakesPerDay && idle.Percentile(95) >= slowWake {
		key, after := "idle.freeze_after", intent.FreezeAfter
		if intent.StopAfter != 0 {
			key, after = "idle.stop_after", intent.StopAfter // only a start is slow
		}
		return []suggestion{{pb.InsightKind_INSIGHT_KIND_LONGER_AWAKE,
			fmt.Sprintf("It woke %.0f times a day, and a visitor waited up to %.1f seconds.", wakesPerDay, idle.Percentile(95).Seconds()),
			fmt.Sprintf("%s: %s", key, minutes(2*time.Duration(after)))}}
	}
	return nil
}

func minutes(period time.Duration) string {
	if period%time.Hour == 0 {
		return fmt.Sprintf("%dh", period/time.Hour)
	}
	return fmt.Sprintf("%dm", (period+time.Minute-1)/time.Minute)
}

// suggestDisks compares the first and the last day of the week.
func suggestDisks(disks map[string][]freeSpace) []suggestion {
	var found []suggestion
	for directory, samples := range disks {
		if len(samples) < recordedHours {
			continue
		}
		first, last := averageFree(samples[:24]), averageFree(samples[len(samples)-24:])
		days := last.at.Sub(first.at).Hours() / 24
		lostPerDay := (first.free - last.free) / days
		if lostPerDay*7 < smallestDiskShare*last.total {
			continue
		}
		if left := samples[len(samples)-1].free / lostPerDay; left <= forecastDays {
			found = append(found, suggestion{kind: pb.InsightKind_INSIGHT_KIND_DISK_FULL,
				text: fmt.Sprintf("The disk of %s is full in about %d days, if it goes on like this week.", directory, int(math.Ceil(left)))})
		}
	}
	slices.SortFunc(found, func(a, b suggestion) int { return cmp.Compare(a.text, b.text) })
	return found
}

func averageFree(samples []freeSpace) freeSpace {
	result := freeSpace{at: samples[0].at.Add(samples[len(samples)-1].at.Sub(samples[0].at) / 2), total: samples[0].total}
	for _, sample := range samples {
		result.free += sample.free / float64(len(samples))
	}
	return result
}
