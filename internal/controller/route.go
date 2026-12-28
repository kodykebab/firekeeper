package controller

import (
	"fmt"
	"net"
	"slices"
	"strconv"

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
			PublicPort: uint32(intent.Route.PublicPort),
		})
	}
	return message, nil
}

// checkRoutes makes sure that each host and each public port leads to one workload of the cluster.
func (p *stackPlan) checkRoutes(tx *store.Tx) error {
	workloads, err := tx.Workloads("")
	if err != nil {
		return err
	}
	owners, routed := map[string]string{}, ""
	publicOwners, public := map[uint16]string{}, []model.Intent{}
	for _, intent := range p.together(workloads) {
		if intent.Route == nil {
			continue
		}
		name := intent.Stack + "/" + intent.Name
		if owner, used := owners[intent.Route.Host]; used {
			return invalid("%s and %s both use the route host %s", owner, name, intent.Route.Host)
		}
		owners[intent.Route.Host] = name
		if port := intent.Route.PublicPort; port != 0 {
			if owner, used := publicOwners[port]; used {
				return invalid("%s and %s both use the public port %d", owner, name, port)
			}
			publicOwners[port] = name
		}
		if intent.Stack == p.name {
			routed = name
			if intent.Route.PublicPort != 0 {
				public = append(public, intent)
			}
		}
	}
	if routed == "" {
		return nil
	}
	nodes, err := tx.Nodes()
	router := routerNode(nodes)
	if router == nil {
		p.warnings = append(p.warnings, routed+" has a route, but no node runs the router. Set `router` in the agent.yaml of one node")
		return err
	}
	for _, intent := range public {
		p.warnings = append(p.warnings, publicWarning(intent, router))
	}
	return err
}

func publicWarning(intent model.Intent, router *store.Node) string {
	port := intent.Route.PublicPort
	warning := fmt.Sprintf("%s/%s is public. Everybody on the internet can open it", intent.Stack, intent.Name)
	if !intent.Isolated() {
		warning += ", and it can connect to your local network"
	}
	if address := publicURL(port, router); address != "" {
		return warning + ". Its address is " + address
	}
	return fmt.Sprintf("%s, as soon as you run `sudo firekeeper-agent-setup public %d` on %s", warning, port, router.Name)
}

// publicURL is empty while the router does not publish the port.
func publicURL(port uint16, router *store.Node) string {
	if router == nil {
		return ""
	}
	for _, address := range router.Information.PublicAddresses {
		host, number, err := net.SplitHostPort(address)
		if err != nil || number != strconv.Itoa(int(port)) {
			continue
		}
		if port != 443 {
			host = address
		}
		return "https://" + host
	}
	return ""
}

func routeURL(host, routerAddress string) string {
	if _, port, err := net.SplitHostPort(routerAddress); err == nil && port != "80" {
		host = net.JoinHostPort(host, port)
	}
	return "http://" + host
}
