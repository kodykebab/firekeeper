package controller

import (
	"net"
	"slices"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// routerNode returns the node that runs the router, or nil. The oldest one wins, so a second one changes nothing.
func routerNode(nodes []store.Node) *store.Node {
	var router *store.Node
	for index, node := range nodes {
		if node.Approved && node.Information.RouterAddress != "" && (router == nil || node.CreatedAt.Before(router.CreatedAt)) {
			router = &nodes[index]
		}
	}
	return router
}

// withRouter adds the router, because a change of any node can change a route.
func withRouter(tx *store.Tx, nodeIDs []string) ([]string, error) {
	nodes, err := tx.Nodes()
	if router := routerNode(nodes); router != nil && !slices.Contains(nodeIDs, router.ID) {
		return append(nodeIDs, router.ID), err
	}
	return nodeIDs, err
}

// routingFor tells a node which router may connect to it, and the router where the workloads are.
func routingFor(tx *store.Tx, nodeID string) (*pb.Routing, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	message := &pb.Routing{}
	router := routerNode(nodes)
	if router == nil {
		return message, nil
	}
	message.RouterKey = router.Key
	if router.ID != nodeID {
		return message, nil
	}
	workloads, err := tx.Workloads("")
	if err != nil {
		return nil, err
	}
	for _, workload := range workloads {
		intent := workload.Intent
		if intent.Route == nil || intent.Desired == model.DesiredRemoved {
			continue
		}
		index := slices.IndexFunc(nodes, func(node store.Node) bool { return node.ID == workload.NodeID })
		if index < 0 || !nodes[index].Approved {
			continue
		}
		message.Targets = append(message.Targets, &pb.RouteTarget{
			Host: intent.Route.Host, WorkloadId: intent.WorkloadID, NodeKey: nodes[index].Key, Addresses: nodes[index].Information.Addresses,
		})
	}
	return message, nil
}

// checkRoutes makes sure that each host leads to one workload of the cluster.
func (p *stackPlan) checkRoutes(tx *store.Tx) error {
	workloads, err := tx.Workloads("")
	if err != nil {
		return err
	}
	owners, routed := map[string]string{}, ""
	for _, intent := range p.together(workloads) {
		if intent.Route == nil {
			continue
		}
		name := intent.Stack + "/" + intent.Name
		if owner, used := owners[intent.Route.Host]; used {
			return invalid("%s and %s both use the route host %s", owner, name, intent.Route.Host)
		}
		owners[intent.Route.Host] = name
		if intent.Stack == p.name {
			routed = name
		}
	}
	if routed == "" {
		return nil
	}
	nodes, err := tx.Nodes()
	if routerNode(nodes) == nil {
		p.warnings = append(p.warnings, routed+" has a route, but no node runs the router. Set `router` in the agent.yaml of one node")
	}
	return err
}

func routeURL(host, routerAddress string) string {
	if _, port, err := net.SplitHostPort(routerAddress); err == nil && port != "80" {
		host = net.JoinHostPort(host, port)
	}
	return "http://" + host
}
