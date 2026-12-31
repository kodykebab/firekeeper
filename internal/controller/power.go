package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (c *Controller) hostPower(ctx context.Context, tx *store.Tx, node store.Node) (*pb.HostPower, error) {
	live := c.fleet.node(node.ID)
	view, err := c.hostSleepView(tx, node, live)
	if err != nil {
		return nil, err
	}

	if node.Sleep.After == 0 && live.online() && callerOf(ctx).can(store.RoleAdmin, "", "") {
		view.Obstacles, err = c.sleepObstacles(tx, node)
		if err != nil {
			return nil, err
		}
	}
	now := time.Now()
	usage, err := c.usageOf(ctx, node.ID, now)
	if err != nil {
		return nil, err
	}
	history := c.metrics.PowerSince(node.ID, now.Add(-usagePeriod), now, usage.hours)
	workloads, err := tx.NodeWorkloads(node.ID)
	if err != nil {
		return nil, err
	}
	return usage.power(node, live, view, history, workloads), nil
}

func (usage nodeUsage) power(node store.Node, live nodeState, view *pb.HostSleep, history metricstore.Power, workloads []store.Workload) *pb.HostPower {
	power := &pb.HostPower{Test: view.Test, Blockers: view.Obstacles}
	power.AwakeSeconds = int64(history.Awake / time.Second)
	power.AsleepSeconds = int64(history.Asleep / time.Second)
	power.Resumes = uint32(len(history.Resumes))
	blockers := map[string]bool{}
	for _, w := range workloads {
		i := w.Intent
		name := i.Stack + "/" + i.Name
		if needsAwakeHost(i) && !i.IsVM() && !i.TakesOver() {
			blockers[name+" is not asleep"] = true
		}
		idle := usage.idle[i.WorkloadID]
		if times := history.NearResumes(idle); times >= 2 {
			power.RecurringWakes = append(power.RecurringWakes, fmt.Sprintf("%s woke within one minute of %d host resumes. App wake P95 over 14 days: %.1f s.", name, times, idle.Percentile(95).Seconds()))
		}
	}
	switch {
	case live.sleeping():
		power.State = "Asleep"
		power.Advice = "Leave this host asleep. Planning does not wake it."
	case !live.online():
		power.State = "Unavailable"
		power.Advice = "Wait for a connection to check current activity."
	case node.Sleep.After == 0:
		power.State = "Sleep off"
		power.Advice = "Review host sleep requirements on the node page."
	case len(power.Blockers) == 0:
		power.State = "Eligible"
		power.Advice = "The agent checks for activity before suspending after " + node.Sleep.After.String() + " of inactivity."
	default:
		power.State = "Awake"
		power.Advice = "Review what keeps this host awake."
		for _, reason := range power.Blockers {
			if !blockers[reason] {
				return power
			}
		}
		power.Advice = "Preview consolidation onto an active host. Moving the always-on apps could allow sleep."
		if len(usage.hours) >= recordedHours {
			// Treat each wake as the start of another idle delay. This is an upper estimate for an empty host.
			additional := max(int64(0), int64((history.Awake-time.Duration(len(history.Resumes)+1)*node.Sleep.After)/time.Second))
			power.AdditionalSeconds = &additional
		}
	}
	return power
}

func (c *Controller) consolidationEffect(tx *store.Tx, from *rebalanceNode) (string, error) {
	if from.Sleep.After == 0 || from.count != 1 {
		return "", nil
	}
	reasons, err := c.sleepObstacles(tx, from.Node)
	if err != nil || len(reasons) > 0 {
		return "", err
	}
	for _, reason := range c.fleet.node(from.ID).sleepObstacles {
		if !strings.HasSuffix(reason, " is not asleep") {
			return "", nil
		}
	}
	return ". This could let " + from.Name + " sleep after its idle delay", nil
}
