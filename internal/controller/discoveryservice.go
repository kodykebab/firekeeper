package controller

import (
	"context"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// discoveryService shows existing workloads. It has no method that changes one of them.
type discoveryService struct{ *Controller }

func (s discoveryService) List(ctx context.Context, request *connect.Request[pb.DiscoveryServiceListRequest]) (*connect.Response[pb.DiscoveryServiceListResponse], error) {
	response := &pb.DiscoveryServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		nodes, err := s.selectNodes(ctx, tx, request.Msg.GetNode())
		if err != nil {
			return err
		}
		for _, node := range nodes {
			found, fresh := s.inventoryOf(node.ID)
			views, err := found.discoveredView(tx, node, fresh, callerOf(ctx).can(store.RoleAdmin, node.ID, ""))
			if err != nil {
				return err
			}
			response.Workloads = append(response.Workloads, views...)
			for _, runtime := range found.failed {
				response.FailedRuntimes = append(response.FailedRuntimes, &pb.FailedRuntime{Node: node.Name, Runtime: runtime})
			}
		}
		return nil
	})
	return connect.NewResponse(response), err
}

// selectNodes returns one node, or all nodes that the caller can see.
func (c *Controller) selectNodes(ctx context.Context, tx *store.Tx, idOrName string) ([]store.Node, error) {
	if idOrName != "" {
		node, err := tx.Node(idOrName)
		if err != nil {
			return nil, err
		}
		return []store.Node{node}, callerOf(ctx).require(store.RoleViewer, node.ID, "")
	}
	nodes, err := tx.Nodes()
	var visible []store.Node
	for _, node := range nodes {
		if callerOf(ctx).can(store.RoleViewer, node.ID, "") {
			visible = append(visible, node)
		}
	}
	return visible, err
}

func (s discoveryService) Observe(ctx context.Context, request *connect.Request[pb.ObserveRequest]) (*connect.Response[pb.ObserveResponse], error) {
	response := &pb.ObserveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		node, workload, found, err := s.findDiscovered(tx, request.Msg.GetId())
		if err != nil {
			return nil, err
		}
		if err := callerOf(ctx).require(store.RoleAdmin, node.ID, ""); err != nil {
			return nil, err
		}
		if err := tx.SaveObserved(store.Observed{ID: request.Msg.GetId(), NodeID: node.ID, Workload: workload, SeenAt: found.at}); err != nil {
			return nil, err
		}
		return []string{node.ID}, tx.AddEvent(store.Event{Kind: "observed.added", Node: node.Name, Workload: workload.Name, Message: "Firekeeper observes the workload and does not change it"})
	})
	return connect.NewResponse(response), err
}

// findDiscovered looks for the ID in the last inventory of each node.
func (c *Controller) findDiscovered(tx *store.Tx, id string) (store.Node, model.Discovered, discovery, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return store.Node{}, model.Discovered{}, discovery{}, err
	}
	for _, node := range nodes {
		found := c.discoveries.of(node.ID)
		for _, workload := range found.workloads {
			if observedID(node.ID, workload) == id {
				return node, workload, found, nil
			}
		}
	}
	return store.Node{}, model.Discovered{}, discovery{}, store.ErrNotFound
}

func (s discoveryService) Unobserve(ctx context.Context, request *connect.Request[pb.UnobserveRequest]) (*connect.Response[pb.UnobserveResponse], error) {
	response := &pb.UnobserveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		observed, node, err := s.findObserved(ctx, tx, request.Msg.GetId(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		if err := tx.DeleteObserved(observed.ID); err != nil {
			return nil, err
		}
		return []string{node.ID}, tx.AddEvent(store.Event{Kind: "observed.removed", Node: node.Name, Workload: observed.Workload.Name, Message: "Firekeeper stopped to observe the workload"})
	})
	return connect.NewResponse(response), err
}
