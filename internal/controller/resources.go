package controller

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
)

func (s metricsService) ListResources(ctx context.Context, request *connect.Request[pb.ListResourcesRequest]) (*connect.Response[pb.ListResourcesResponse], error) {
	response := &pb.ListResourcesResponse{}
	name := request.Msg.GetStack()
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		var current store.Node
		if name != "" {
			_, node, _, err := s.stack(ctx, tx, name, store.RoleAdmin)
			if err != nil {
				return err
			}
			current = node
		}
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		if response.Strategy, err = tx.Strategy(); err != nil {
			return err
		}
		for _, node := range nodes {
			if !node.Approved || !callerOf(ctx).can(store.RoleViewer, node.ID, "") {
				continue
			}
			need, err := s.memoryNeed(ctx, tx, &stackPlan{node: node})
			if err != nil {
				return err
			}
			row := &pb.NodeResources{Sleeping: s.fleet.node(node.ID).sleeping(), Labels: node.Labels, Node: node.Name, Online: s.fleet.node(node.ID).online(), CapacityBytes: need.total, ReserveBytes: need.reserve, ContainersBytes: need.containers, VmsBytes: need.domains, ObservedBytes: need.observed}
			if request.Msg.GetIncludePower() {
				row.Power, err = s.hostPower(ctx, tx, node)
				if err != nil {
					return err
				}
			}
			if need.total > 0 && len(need.unknown) == 0 && !need.missingPeak {
				left := need.freeBytes()
				row.AvailableBytes = &left
			}
			if row.Online {
				if err := s.sampleUsage(ctx, node.ID, row); err != nil {
					return err
				}
			}
			if name != "" {
				switch {
				case current.ID == node.ID:
					row.Placement = "Current host. A manifest update keeps this stack here."
				case !callerOf(ctx).can(store.RoleAdmin, node.ID, ""):
					row.Placement = "Requires node admin access"
				default:
					_, _, warnings, err := (stackService{s.Controller}).newMove(ctx, tx, name, node.Name)
					switch {
					case connect.CodeOf(err) == connect.CodeFailedPrecondition:
						row.Placement = err.Error()
					case errors.Is(err, store.ErrInvalid):
						row.Placement = strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": ")
					case err != nil:
						return err
					default:
						row.Placement = strings.Join(append([]string{"Can move"}, warnings...), ". ")
					}
				}
			}
			response.Nodes = append(response.Nodes, row)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

// sampleUsage never substitutes an older observation for a gap in the latest complete interval.
func (c *Controller) sampleUsage(ctx context.Context, id string, row *pb.NodeResources) error {
	now := time.Now()
	series, err := c.metrics.Query(ctx, metricstore.Request{NodeID: id, Targets: []string{metrics.Node}, Names: []string{"memory.used", "cpu.user", "cpu.system"}, From: now.Add(-time.Minute), To: now, Step: metricstore.TenSeconds}, now)
	if err != nil {
		return err
	}
	values := map[string]float64{}
	for _, one := range series {
		if len(one.Points) == 0 {
			continue
		}
		last := one.Points[len(one.Points)-1]
		if last.Gap == metrics.GapNone {
			values[one.Name] = last.Value
		}
	}
	if v, ok := values["memory.used"]; ok {
		b := int64(v)
		row.UsedBytes = &b
	}
	user, u := values["cpu.user"]
	system, k := values["cpu.system"]
	if u && k {
		total := user + system
		row.CpuPercent = &total
	}
	return nil
}
