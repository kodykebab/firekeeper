package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func (s metricsService) PlanRebalance(ctx context.Context, request *connect.Request[pb.PlanRebalanceRequest]) (*connect.Response[pb.PlanRebalanceResponse], error) {
	plan := &pb.PlanRebalanceResponse{Strategy: request.Msg.GetStrategy()}
	err := s.store.Try(ctx, func(tx *store.Tx) error {
		if plan.Strategy == "" {
			strategy, err := tx.Strategy()
			if err != nil {
				return err
			}
			plan.Strategy = strategy
		}
		if err := (model.Placement{Strategy: plan.Strategy}).Validate(""); err != nil {
			return invalid("%v", err)
		}
		return s.rebalance(ctx, tx, plan)
	})
	return connect.NewResponse(plan), err
}

type rebalanceNode struct {
	nodeRoom
	count, load        int
	copied             int64
	receiving, sending bool
}

func (c *Controller) rebalanceNode(ctx context.Context, tx *store.Tx, node store.Node, strategy string) (*rebalanceNode, error) {
	live := c.fleet.node(node.ID)
	if !node.Approved || !live.online() || live.inMaintenance() || c.checkHold(node) != nil {
		return nil, invalid("needs an approved, online host outside maintenance or recovery")
	}
	need, err := c.memoryNeed(ctx, tx, &stackPlan{node: node})
	if err != nil {
		return nil, err
	}
	if need.total == 0 || len(need.unknown) > 0 || need.missingPeak {
		return nil, invalid("incomplete memory accounting")
	}
	option := candidate{plan: stackPlan{node: node, rules: model.Placement{Strategy: strategy}}}
	if err := c.rank(ctx, tx, &option); err != nil {
		return nil, err
	}
	if option.load == 101 {
		return nil, invalid("no recent CPU reading")
	}
	return &rebalanceNode{nodeRoom: nodeRoom{node, need.freeBytes()}, count: option.count, load: option.load}, nil
}

func (from *rebalanceNode) benefit(to *rebalanceNode, strategy string, size int64) string {
	if float64(to.freeBytes-size) < spareShare*float64(to.Information.MemoryBytes) {
		return ""
	}
	switch strategy {
	case "spread":
		if from.count > to.count+1 {
			return fmt.Sprintf("Reduce the stack count gap from %d to %d", from.count-to.count, from.count-to.count-2)
		}
	case "consolidate":
		if to.count >= from.count && to.count > 0 {
			return fmt.Sprintf("Concentrate stacks on %s, leaving %d on %s", to.Name, from.count-1, from.Name)
		}
	case "performance":
		if from.load >= to.load+2 && !from.sending && !to.receiving {
			return "Move to a host with at least two lower CPU load bands"
		}
	case "balanced":
		if from.short() && size > 0 {
			return "Relieve memory pressure on " + from.Name
		}
	}
	return ""
}

func (c *Controller) rebalance(ctx context.Context, tx *store.Tx, plan *pb.PlanRebalanceResponse) error {
	nodes, err := tx.Nodes()
	if err != nil {
		return err
	}
	var hosts []*rebalanceNode
	for _, node := range nodes {
		if !node.Approved {
			continue
		}
		host, err := c.rebalanceNode(ctx, tx, node, plan.Strategy)
		if errors.Is(err, store.ErrInvalid) {
			plan.Skipped = append(plan.Skipped, node.Name+": "+strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
			continue
		}
		if err != nil {
			return err
		}
		hosts = append(hosts, host)
	}
	slices.SortFunc(hosts, func(a, b *rebalanceNode) int {
		order := cmp.Compare(a.freeBytes, b.freeBytes)
		switch plan.Strategy {
		case "spread":
			order = cmp.Compare(b.count, a.count)
		case "consolidate":
			order = cmp.Compare(a.count, b.count)
		case "performance":
			order = cmp.Compare(b.load, a.load)
		}
		return cmp.Or(order, cmp.Compare(a.Name, b.Name))
	})
	// Bound the time spent holding the trial transaction. A receiver never becomes a source.
	pairs := 0
	for _, from := range hosts {
		if from.receiving || (plan.Strategy == "balanced" && !from.short()) {
			continue
		}
		stacks, err := movableStacks(tx, from.ID)
		if err != nil {
			return err
		}
		for _, stack := range stacks {
			if plan.Strategy == "balanced" && !from.short() {
				break
			}
			if strategy := stack.Placement.Strategy; strategy != "" && strategy != plan.Strategy {
				plan.Skipped = append(plan.Skipped, stack.Name+": stack requests "+strategy)
				continue
			}
			var best *rebalanceChoice
			reason := "no improving destination with 25% memory free"
			for _, to := range hosts {
				if from == to || to.sending || to.Sleep.After > 0 {
					continue
				}
				pairs++
				if pairs > 512 || len(plan.Steps) >= 16 {
					plan.Skipped = append(plan.Skipped, "Planning limit reached. Review this batch first.")
					return nil
				}
				if from.benefit(to, plan.Strategy, stack.memoryBytes) == "" {
					continue
				}
				choice, err := c.rebalanceChoice(ctx, tx, stack, from, to, plan.Strategy)
				if errors.Is(err, store.ErrInvalid) || connect.CodeOf(err) == connect.CodeFailedPrecondition {
					reason = to.Name + ": " + strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": ")
					continue
				}
				if err != nil {
					return err
				}
				if best == nil || choice.option.compare(best.option) < 0 {
					best = choice
				}
			}
			if best == nil {
				plan.Skipped = append(plan.Skipped, stack.Name+": "+reason)
				continue
			}
			to := best.to
			if err := placeStack(tx, &best.move, stack.Stack, to.ID, best.move.Volumes); err != nil {
				return err
			}
			from.sending, to.receiving = true, true
			from.freeBytes, to.freeBytes = best.step.SourceAfterBytes, best.step.DestinationAfterBytes
			from.count--
			to.count++
			to.copied += best.step.CopyBytes
			plan.Steps = append(plan.Steps, best.step)
		}
	}
	return nil
}

type rebalanceChoice struct {
	step   *pb.RebalanceStep
	move   store.Move
	to     *rebalanceNode
	option candidate
}

func (c *Controller) rebalanceChoice(ctx context.Context, tx *store.Tx, stack movableStack, from, to *rebalanceNode, strategy string) (*rebalanceChoice, error) {
	benefit := from.benefit(to, strategy, stack.memoryBytes)
	if benefit == "" || to.Sleep.After > 0 || (stack.Placement.Strategy != "" && stack.Placement.Strategy != strategy) {
		return nil, invalid("this move no longer improves placement")
	}
	left, err := c.roomAfterMove(ctx, tx, stack, from.Node, to.Node)
	if err != nil {
		return nil, err
	}
	if left != to.freeBytes-stack.memoryBytes {
		return nil, invalid("memory changed during planning")
	}
	move, saved, warnings, err := (stackService{c}).newMove(ctx, tx, stack.Name, to.Name)
	if err != nil {
		return nil, err
	}
	links, err := tx.Links()
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.Link.Stack == stack.Name {
			warnings = append(warnings, fmt.Sprintf("%s loses its connection to %s/%s while the stack moves", link.Stack, stack.Name, link.Workload))
		}
		if link.Stack != stack.Name {
			continue
		}
		target, err := linkTarget(tx, link.Link)
		if errors.Is(err, store.ErrNotFound) {
			return nil, invalid("the link %s has no target", link.Name)
		}
		if err != nil {
			return nil, err
		}
		if !c.fleet.node(target.NodeID).online() || target.Intent.Desired != model.DesiredRunning {
			return nil, invalid("the target of the link %s is stopped or offline", link.Name)
		}
		warnings = append(warnings, fmt.Sprintf("the link %s reconnects to %s/%s", link.Name, link.Link.Stack, link.Workload))
	}
	step := &pb.RebalanceStep{Stack: saved.Name, Revision: saved.Revision, From: from.Name, To: to.Name, SourceBeforeBytes: from.freeBytes, SourceAfterBytes: from.freeBytes + stack.memoryBytes, DestinationBeforeBytes: to.freeBytes, DestinationAfterBytes: left, Benefit: benefit, Warnings: warnings}
	if len(move.Volumes) > 0 {
		step.Warnings = append(step.Warnings, fmt.Sprintf("Volumes to copy: %d. Old copies stay on %s", len(move.Volumes), from.Name))
		step.CopyBytes, err = c.rebalanceCopy(ctx, tx, saved, to)
		if err != nil {
			return nil, err
		}
	}
	rules := stack.Placement
	rules.Strategy = strategy
	option := candidate{plan: stackPlan{node: to.Node, rules: rules, freeBytes: left}}
	if err := c.rank(ctx, tx, &option); err != nil {
		return nil, err
	}
	return &rebalanceChoice{step, move, to, option}, nil
}

func (c *Controller) rebalanceCopy(ctx context.Context, tx *store.Tx, stack store.Stack, to *rebalanceNode) (int64, error) {
	targets, err := c.backupTargets(tx)
	if err != nil {
		return 0, err
	}
	if directory := targets[stack.Backup.Target].Directory; directory != nil && !c.fleet.node(directory.NodeID).online() {
		return 0, invalid("the backup host is offline")
	}
	repos, err := tx.BackupRepositories()
	if err != nil {
		return 0, err
	}
	for _, repo := range repos {
		if repo.Stack != stack.Name || repo.Target != stack.Backup.Target {
			continue
		}
		status := repo.Status
		if status.Running != "" || status.Error != "" || len(status.Backups) == 0 || status.Backups[0].SizeBytes <= 0 {
			break
		}
		size := status.Backups[0].SizeBytes
		usage, err := c.usageOf(ctx, to.ID, time.Now())
		if err != nil {
			return 0, err
		}
		disks := forecastDisks(usage.disks)
		directory := diskOf(to.Information.VolumeDirectory, disks)
		for _, disk := range disks {
			samples := usage.disks[disk.directory]
			if disk.directory == directory && time.Since(samples[len(samples)-1].at) < 3*usageAge && disk.free-float64(to.copied)-float64(size) >= max(leastFreeBytes, leastFreeShare*disk.total) {
				return size, nil
			}
		}
		return 0, invalid("insufficient or unknown disk space for the estimated copy")
	}
	return 0, invalid("needs a successful backup with a known size")
}
