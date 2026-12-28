package controller

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	defaultIdlePeriod = 7 * 24 * time.Hour
	maximumIdlePeriod = 90 * 24 * time.Hour
)

func (s metricsService) ListIdle(ctx context.Context, request *connect.Request[pb.ListIdleRequest]) (*connect.Response[pb.ListIdleResponse], error) {
	period := defaultIdlePeriod
	if request.Msg.GetPeriod() != nil {
		period = request.Msg.GetPeriod().AsDuration()
	}
	if period < time.Hour || period > maximumIdlePeriod {
		return nil, invalid("the period must be from 1 hour to 90 days")
	}
	response := &pb.ListIdleResponse{}
	nodeIDs := map[string]string{} // by workload ID
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		facts, err := s.readClusterFacts(tx)
		if err != nil {
			return err
		}
		workloads, err := tx.Workloads("")
		if err != nil {
			return err
		}
		for _, workload := range workloads {
			if workload.Intent.FreezeAfter == 0 || workload.Intent.Desired == model.DesiredRemoved || !callerOf(ctx).can(store.RoleViewer, workload.NodeID, workload.Intent.Stack) {
				continue
			}
			node, err := tx.Node(workload.NodeID)
			if err != nil {
				return err
			}
			nodeIDs[workload.Intent.WorkloadID] = node.ID
			response.Workloads = append(response.Workloads, &pb.IdleWorkload{Workload: s.workloadView(node, workload, facts)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	from, nodes := time.Now().Add(-period), map[string]map[string]metricstore.Idle{}
	for _, view := range response.Workloads {
		id := view.GetWorkload().GetId()
		nodeID := nodeIDs[id]
		if nodes[nodeID] == nil {
			if nodes[nodeID], err = s.metrics.Idle(ctx, nodeID, from); err != nil {
				return nil, err
			}
		}
		idle := nodes[nodeID][id]
		view.Asleep, view.Awake, view.Wakes = durationpb.New(idle.Asleep), durationpb.New(idle.Awake), uint32(len(idle.Wakes))
		if len(idle.Wakes) > 0 {
			view.WakeP50, view.WakeP95 = durationpb.New(idle.Percentile(50)), durationpb.New(idle.Percentile(95))
		}
	}
	return connect.NewResponse(response), nil
}
