package controller

import (
	"context"
	"maps"
	"slices"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func (s metricsService) SetPlacement(ctx context.Context, request *connect.Request[pb.SetPlacementRequest]) (*connect.Response[pb.SetPlacementResponse], error) {
	r := request.Msg
	response := &pb.SetPlacementResponse{}
	err := s.change(ctx, r, response, func(tx *store.Tx) ([]string, error) {
		if r.GetStrategy() != "" && r.GetNode() == "" && r.GetLabel() == "" && r.GetValue() == "" {
			if err := (model.Placement{Strategy: r.GetStrategy()}).Validate(""); err != nil {
				return nil, invalid("%v", err)
			}
			return nil, tx.SaveStrategy(r.GetStrategy())
		}
		if r.GetStrategy() != "" || r.GetNode() == "" || r.GetLabel() == "" {
			return nil, invalid("choose a strategy or set a node label")
		}
		node, err := tx.Node(r.GetNode())
		if err != nil {
			return nil, err
		}
		if r.GetValue() == "" {
			delete(node.Labels, r.GetLabel())
		} else {
			node.Labels[r.GetLabel()] = r.GetValue()
		}
		if err := (model.Placement{Require: node.Labels}).Validate(""); err != nil {
			return nil, invalid("%v", err)
		}
		return nil, tx.SaveLabels(node.ID, node.Labels)
	})
	return connect.NewResponse(response), err
}

func checkLabels(rules model.Placement, node store.Node) error {
	for _, key := range slices.Sorted(maps.Keys(rules.Require)) {
		if node.Labels[key] != rules.Require[key] {
			return invalid("%s needs label %s=%s", node.Name, key, rules.Require[key])
		}
	}
	return nil
}

func (c *Controller) rank(ctx context.Context, tx *store.Tx, option *candidate) error {
	node, rules := option.plan.node, option.plan.rules
	option.strategy = rules.Strategy
	if option.strategy == "" {
		var err error
		option.strategy, err = tx.Strategy()
		if err != nil {
			return err
		}
	}
	if rules.Storage != "" {
		if _, loc := storageLocation(node, rules); loc.Class == rules.Storage {
			option.matches++
		}
	}
	for key, value := range rules.Prefer {
		if node.Labels[key] == value {
			option.matches++
		}
	}
	if len(rules.PreferWith)+len(rules.AvoidWith) > 0 || option.strategy == "spread" || option.strategy == "consolidate" {
		workloads, err := tx.NodeWorkloads(node.ID)
		if err != nil {
			return err
		}
		stacks := map[string]bool{}
		for _, w := range workloads {
			if w.Intent.Desired != model.DesiredRemoved {
				stacks[w.Intent.Stack] = true
			}
		}
		for _, name := range rules.PreferWith {
			if stacks[name] {
				option.matches++
			}
		}
		for _, name := range rules.AvoidWith {
			if stacks[name] {
				option.matches--
			}
		}
		option.count = len(stacks)
	}
	if option.strategy == "performance" {
		row := &pb.NodeResources{}
		if err := c.sampleUsage(ctx, node.ID, row); err != nil {
			return err
		}
		option.load = 101
		if row.CpuPercent != nil {
			option.load = int(row.GetCpuPercent() / 10)
		}
	}
	return nil
}
