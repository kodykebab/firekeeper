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
	recordedHours    = 72
	memoryStepBytes  = 32 * mebibyte
	smallestLimit    = 128 * mebibyte
	throttledPercent = 20.0
	slowWake         = time.Second
	manyWakesPerDay  = 24
	forecastDays     = 30
)

// suggestion is a change that the user can make.
type suggestion struct {
	kind pb.InsightKind
	text string
	// change is what the manifest needs, or empty.
	change string
	edit   func(*model.Intent)
}

// ListInsights suggests changes and makes none.
func (s metricsService) ListInsights(ctx context.Context, request *connect.Request[pb.ListInsightsRequest]) (*connect.Response[pb.ListInsightsResponse], error) {
	type candidate struct {
		store.Workload
		changedAt time.Time
	}
	workloads := map[string][]candidate{} // by node ID
	var nodes []store.Node
	var moves []*pb.Insight
	saving := false
	var margin int32
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		if nodes, err = tx.Nodes(); err != nil {
			return err
		}
		if saving, margin, err = tx.SavingSuggestions(); err != nil {
			return err
		}
		if moves, err = s.suggestMoves(ctx, tx, nodes); err != nil {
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
	response, now := &pb.ListInsightsResponse{Insights: moves}, time.Now()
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
			hours := usage.workloads[intent.WorkloadID]
			if request.Msg.GetExplain() {
				response.History = append(response.History, usageHistory(node.Name, intent, hours, workload.changedAt, now))
			}
			found := append(suggestLimits(intent, hours, workload.changedAt, saving, margin), suggestIdle(intent, usage.idle[intent.WorkloadID], now.Sub(workload.changedAt))...)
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

// suggestLimits looks only at whole hours with the present limits. A saving suggestion counts the average use, not the peak.
func suggestLimits(intent model.Intent, hours []hourOfUse, changedAt time.Time, saving bool, margin int32) []suggestion {
	var found []suggestion
	var used, peak, kills float64
	var measured, averages, cpuHours, throttled int
	for _, hour := range hours {
		if hour.start.Before(changedAt) {
			continue
		}
		kills = max(kills, hour.kills)
		if hour.peakBytes >= 0 {
			measured++
			peak = max(peak, hour.peakBytes)
			if hour.usedBytes >= 0 {
				used += hour.usedBytes
				averages++
			}
		}
		if hour.throttledPercent >= 0 {
			cpuHours++
		}
		if hour.throttledPercent >= throttledPercent {
			throttled++
		}
	}
	limit := intent.Container.MemoryBytes
	// The peak has the file cache too, so the app itself needs less.
	needed, reason := peak, fmt.Sprintf("It never used more than %d MiB", int64(peak)/mebibyte)
	if saving {
		measured = averages
	}
	if saving && measured > 0 {
		needed = used / float64(measured)
		reason = fmt.Sprintf("It used %d MiB on average", int64(needed)/mebibyte)
	}
	enough := max(smallestLimit, (int64(math.Ceil(needed*float64(100+margin)/100))+memoryStepBytes-1)/memoryStepBytes*memoryStepBytes)
	switch {
	case kills > 0:
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_MORE_MEMORY,
			fmt.Sprintf("The system ended a process because %d MiB of memory are too little.", limit/mebibyte), fmt.Sprintf("container.memory: %dMi", 2*limit/mebibyte), func(i *model.Intent) { i.Container.MemoryBytes = 2 * limit }})
	case measured >= recordedHours && enough <= limit/2:
		text := fmt.Sprintf("%s of its %d MiB of memory in %d hours. With a %d%% margin and rounding, this frees %d MiB of reservations.", reason, limit/mebibyte, measured, margin, (limit-enough)/mebibyte)
		if int64(peak) > enough {
			text += fmt.Sprintf(" At its peak, it needed %d MiB, so the system can end it then.", int64(peak)/mebibyte)
		}
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_LESS_MEMORY, text, fmt.Sprintf("container.memory: %dMi", enough/mebibyte), func(i *model.Intent) { i.Container.MemoryBytes = enough }})
	}
	if processors := intent.Container.CPUs; processors > 0 && cpuHours >= recordedHours && throttled*20 >= cpuHours {
		found = append(found, suggestion{pb.InsightKind_INSIGHT_KIND_MORE_PROCESSOR,
			fmt.Sprintf("Its limit of %g CPUs slowed it down in %d of %d hours.", processors, throttled, cpuHours), fmt.Sprintf("container.cpus: %g", 2*processors), func(i *model.Intent) { i.Container.CPUs = 2 * processors }})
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
			fmt.Sprintf("Nobody used it in %d days. It sleeps, but keeps its memory.", int(recorded.Hours()/24)), "idle.stop_after: 1h", func(i *model.Intent) { i.StopAfter = model.Duration(time.Hour) }}}
	}
	if wakesPerDay := float64(len(idle.Wakes)) / (recorded.Hours() / 24); wakesPerDay >= manyWakesPerDay && idle.Percentile(95) >= slowWake {
		key, after := "idle.freeze_after", intent.FreezeAfter
		if intent.StopAfter != 0 {
			key, after = "idle.stop_after", intent.StopAfter // only a start is slow
		}
		return []suggestion{{pb.InsightKind_INSIGHT_KIND_LONGER_AWAKE,
			fmt.Sprintf("It woke %.0f times a day, and a visitor waited up to %.1f seconds.", wakesPerDay, idle.Percentile(95).Seconds()),
			fmt.Sprintf("%s: %s", key, minutes(2*time.Duration(after))), func(i *model.Intent) {
				value := model.Duration((2*time.Duration(after) + time.Minute - 1) / time.Minute * time.Minute)
				if i.StopAfter != 0 {
					i.StopAfter = value
				} else {
					i.FreezeAfter = value
				}
			}}}
	}
	return nil
}

func minutes(period time.Duration) string {
	if period%time.Hour == 0 {
		return fmt.Sprintf("%dh", period/time.Hour)
	}
	return fmt.Sprintf("%dm", (period+time.Minute-1)/time.Minute)
}

// GetMemorySuggestions returns how much memory a suggestion leaves to a container.
func (s metricsService) GetMemorySuggestions(ctx context.Context, _ *connect.Request[pb.GetMemorySuggestionsRequest]) (*connect.Response[pb.GetMemorySuggestionsResponse], error) {
	response := &pb.GetMemorySuggestionsResponse{Suggestions: pb.MemorySuggestions_MEMORY_SUGGESTIONS_CAREFUL}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		saving, margin, err := tx.SavingSuggestions()
		response.MarginPercent = margin
		if saving {
			response.Suggestions = pb.MemorySuggestions_MEMORY_SUGGESTIONS_SAVING
		}
		return err
	})
	return connect.NewResponse(response), err
}

// SetMemorySuggestions saves the choice for the cluster.
func (s metricsService) SetMemorySuggestions(ctx context.Context, request *connect.Request[pb.SetMemorySuggestionsRequest]) (*connect.Response[pb.SetMemorySuggestionsResponse], error) {
	response := &pb.SetMemorySuggestionsResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		margin := request.Msg.MarginPercent
		if margin != nil && (*margin < 10 || *margin > 200) {
			return nil, invalid("choose a memory margin from 10 to 200 percent")
		}
		switch request.Msg.GetSuggestions() {
		case pb.MemorySuggestions_MEMORY_SUGGESTIONS_CAREFUL:
			return nil, tx.SaveSuggestions(false, margin)
		case pb.MemorySuggestions_MEMORY_SUGGESTIONS_SAVING:
			return nil, tx.SaveSuggestions(true, margin)
		}
		return nil, invalid("choose careful or saving")
	})
	return connect.NewResponse(response), err
}

func suggestDisks(disks map[string][]freeSpace) []suggestion {
	var found []suggestion
	for _, disk := range forecastDisks(disks) {
		if disk.daysLeft <= forecastDays {
			found = append(found, suggestion{kind: pb.InsightKind_INSIGHT_KIND_DISK_FULL,
				text: fmt.Sprintf("The disk of %s is full in about %d days, if it goes on like this week.", disk.directory, int(math.Ceil(disk.daysLeft)))})
		}
	}
	return found
}

// ReviewInsight prepares a draft from the current stack and the same observations as ListInsights.
func (s metricsService) ReviewInsight(ctx context.Context, request *connect.Request[pb.ReviewInsightRequest]) (*connect.Response[pb.ReviewInsightResponse], error) {
	r := request.Msg
	response := &pb.ReviewInsightResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		stack, node, workloads, err := s.stack(ctx, tx, r.Stack, store.RoleAdmin)
		if err != nil {
			return err
		}
		saving, margin, err := tx.SavingSuggestions()
		if err != nil {
			return err
		}
		for index := range workloads {
			intent := &workloads[index].Intent
			if intent.Name != r.Workload || !intent.IsService() {
				continue
			}
			changed, err := tx.ChangedAt(*intent)
			if err != nil {
				return err
			}
			now := time.Now()
			usage, err := s.usageOf(ctx, node.ID, now)
			if err != nil {
				return err
			}
			suggestions := append(suggestLimits(*intent, usage.workloads[intent.WorkloadID], changed, saving, margin), suggestIdle(*intent, usage.idle[intent.WorkloadID], now.Sub(changed))...)
			for _, one := range suggestions {
				if one.kind != r.Kind {
					continue
				}
				one.edit(intent)
				response.Revision, response.Reason, response.Setting = stack.Revision, one.text, one.change
				response.Manifest, err = exportStack(stack, node, workloads)
				return err
			}
		}
		return invalid("this suggestion no longer applies. Refresh insights")
	})
	return connect.NewResponse(response), err
}
