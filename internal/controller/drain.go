package controller

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func (s metricsService) PlanDrain(ctx context.Context, request *connect.Request[pb.PlanDrainRequest]) (*connect.Response[pb.PlanDrainResponse], error) {
	r := request.Msg
	result := &pb.PlanDrainResponse{Plan: &pb.PlanRebalanceResponse{Strategy: "drain"}}
	err := s.store.Try(ctx, func(tx *store.Tx) error {
		source, err := tx.Node(r.Node)
		if err != nil {
			return err
		}
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		result.Held = s.fleet.node(source.ID).inMaintenance()
		result.Blockers, err = s.drainBlockers(tx, source, nodes)
		if err != nil || result.Held {
			return err
		}
		from, err := s.rebalanceNode(ctx, tx, source, "drain")
		if errors.Is(err, store.ErrInvalid) {
			result.Blockers = append(result.Blockers, textOf(err))
			return nil
		}
		if err != nil {
			return err
		}
		stacks, err := movableStacks(tx, source.ID)
		if err != nil {
			return err
		}
		workloads, err := tx.NodeWorkloads(source.ID)
		if err != nil {
			return err
		}
		for _, w := range workloads {
			if !slices.ContainsFunc(stacks, func(st movableStack) bool { return st.Name == w.Intent.Stack }) {
				result.Blockers = append(result.Blockers, w.Intent.Stack+" is busy")
				break
			}
		}
		for _, name := range slices.Sorted(maps.Keys(r.Destinations)) {
			if r.Destinations[name] == "" || !slices.ContainsFunc(stacks, func(st movableStack) bool { return st.Name == name }) {
				return invalid("check the destination override for %s", name)
			}
		}
		// Bound the trial, and never offer a partial evacuation for approval.
		if len(stacks) > 16 || len(stacks)*max(0, len(nodes)-1) > 512 {
			result.Blockers = append(result.Blockers, "Plan up to 16 moves and 512 candidate pairs. Move individual stacks first.")
			return nil
		}
		destinations := map[string]*rebalanceNode{}
		for _, node := range nodes {
			if node.ID == source.ID || !node.Approved {
				continue
			}
			host, err := s.rebalanceNode(ctx, tx, node, "drain")
			if errors.Is(err, store.ErrInvalid) {
				result.Plan.Skipped = append(result.Plan.Skipped, node.Name+": "+textOf(err))
				continue
			}
			if err != nil {
				return err
			}
			destinations[node.Name] = host
		}
		// Place the largest stacks before the smaller ones.
		slices.Reverse(stacks)
		for _, stack := range stacks {
			var best *rebalanceChoice
			reason := "no available destination"
			override := r.Destinations[stack.Name]
			if override != "" {
				reason = override + " is not an available destination"
			}
			for _, name := range slices.Sorted(maps.Keys(destinations)) {
				if override != "" && name != override {
					continue
				}
				to := destinations[name]
				choice, err := s.rebalanceChoice(ctx, tx, stack, from, to, "drain")
				if errors.Is(err, store.ErrInvalid) || connect.CodeOf(err) == connect.CodeFailedPrecondition {
					reason = name + ": " + strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": ")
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
				result.Blockers = append(result.Blockers, stack.Name+": "+reason)
				continue
			}
			to := best.to
			if err := placeStack(tx, &best.move, stack.Stack, to.ID, best.move.Volumes); err != nil {
				return err
			}
			from.freeBytes, to.freeBytes = best.step.SourceAfterBytes, best.step.DestinationAfterBytes
			to.copied += best.step.CopyBytes
			result.Plan.Steps = append(result.Plan.Steps, best.step)
		}
		return nil
	})
	return connect.NewResponse(result), err
}

func (c *Controller) drainBlockers(tx *store.Tx, node store.Node, nodes []store.Node) ([]string, error) {
	reasons, err := c.fixedRoles(tx, node, nodes)
	if err != nil {
		return nil, err
	}
	live := c.fleet.node(node.ID)
	if !node.Approved || !live.online() || c.checkHold(node) != nil {
		reasons = append(reasons, "needs an approved online node outside recovery")
	}
	for _, reason := range live.reasons {
		if reason != string(model.ReasonMaintenance) {
			reasons = append(reasons, reason)
		}
	}
	found, fresh := c.inventoryOf(node.ID)
	if !fresh || len(found.failed) > 0 || len(found.workloads) >= maximumDiscovered {
		reasons = append(reasons, "needs a fresh, complete inventory of the runtimes")
	}
	for _, w := range found.workloads {
		switch w.State {
		case model.ObservedStopped, model.ObservedMissing, model.ObservedCrashed:
		default:
			reasons = append(reasons, "check unmanaged workload "+w.Name)
		}
	}
	moves, err := tx.Moves()
	if err != nil {
		return nil, err
	}
	for _, m := range moves {
		if !m.Finished() && (m.From == node.ID || m.To == node.ID) {
			reasons = append(reasons, m.Stack+" is moving")
		}
	}
	requests, err := tx.BackupRequests()
	if err != nil {
		return nil, err
	}
	for _, r := range requests {
		if r.NodeID == node.ID && r.FinishedAt.IsZero() {
			reasons = append(reasons, "an unfinished backup operation needs this host")
			break
		}
	}
	return reasons, nil
}
