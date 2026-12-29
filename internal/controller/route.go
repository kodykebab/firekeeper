package controller

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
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

// withRouting adds the nodes whose routing a change of another node can change. Links can connect any two nodes.
func withRouting(tx *store.Tx, nodeIDs []string) ([]string, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	links, err := tx.Links()
	if len(links) > 0 {
		nodeIDs = nil
		for _, node := range nodes {
			nodeIDs = append(nodeIDs, node.ID)
		}
		return nodeIDs, err
	}
	if router := routerNode(nodes); router != nil && !slices.Contains(nodeIDs, router.ID) {
		return append(nodeIDs, router.ID), err
	}
	return nodeIDs, err
}

// routingFor tells a node about its links and which router may connect to it, and the router where the workloads are.
func (c *Controller) routingFor(tx *store.Tx, nodeID string) (*pb.Routing, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	message := &pb.Routing{}
	if err := addLinks(tx, message, nodes, nodeID); err != nil {
		return nil, err
	}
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
		target := &pb.RouteTarget{
			Host: intent.Route.Host, WorkloadId: intent.WorkloadID, NodeKey: nodes[index].Key, Addresses: nodes[index].Information.Addresses,
			PublicPort: uint32(intent.Route.PublicPort), PublicHost: intent.Route.PublicHost,
		}
		if nodes[index].Sleep.After != 0 {
			target.NetworkCard = wire.FromNetworkCard(nodes[index].Information.NetworkCard)
		}
		message.Targets = append(message.Targets, target)
	}
	tunnel, err := tx.Cloudflare()
	if errors.Is(err, store.ErrNotFound) || tunnel.Leaving {
		return message, nil
	}
	if err != nil {
		return nil, err
	}
	token, err := c.secrets.open(tunnelTokenName, tunnel.TunnelToken)
	message.TunnelToken = string(token)
	return message, err
}

// checkRoutes makes sure that each host, public port and public host leads to one workload of the cluster.
func (p *stackPlan) checkRoutes(tx *store.Tx) error {
	workloads, err := tx.Workloads("")
	if err != nil {
		return err
	}
	owners, routed := map[string]string{}, ""
	publicOwners, public := map[string]string{}, []model.Intent{}
	var open []string // private workloads of this stack that reach the local network
	for _, intent := range p.together(workloads) {
		name := intent.Stack + "/" + intent.Name
		if intent.Stack == p.name && !intent.Isolated() && (intent.Route == nil || !intent.Route.IsPublic()) {
			open = append(open, name)
		}
		if intent.Route == nil {
			continue
		}
		if owner, used := owners[intent.Route.Host]; used {
			return invalid("%s and %s both use the route host %s", owner, name, intent.Route.Host)
		}
		owners[intent.Route.Host] = name
		if intent.Route.IsPublic() {
			entry := "host " + intent.Route.PublicHost
			if port := intent.Route.PublicPort; port != 0 {
				entry = fmt.Sprintf("port %d", port)
			}
			if owner, used := publicOwners[entry]; used {
				return invalid("%s and %s both use the public %s", owner, name, entry)
			}
			publicOwners[entry] = name
		}
		if intent.Stack == p.name {
			routed = name
			if intent.Route.IsPublic() {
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
		p.warnings = append(p.warnings, publicWarning(intent, router, p.cloudflare))
	}
	if len(public) > 0 && len(open) > 0 {
		p.warnings = append(p.warnings, strings.Join(open, " and ")+" can connect to your local network. A person who takes over the public app can get there through it")
	}
	return err
}

func publicWarning(intent model.Intent, router *store.Node, cloudflare *pb.Cloudflare) string {
	warning := fmt.Sprintf("%s/%s is public. Everybody on the internet can open it", intent.Stack, intent.Name)
	if !intent.Isolated() {
		warning += ", and it can connect to your local network"
	}
	host := intent.Route.PublicHost
	if domain := domainOf(host, cloudflare.GetDomains()); domain != "" && strings.Count(host, ".") > strings.Count(domain, ".")+1 {
		warning += ". The free certificate of Cloudflare covers only one level below " + domain + ", so browsers can refuse " + host
	}
	address, problem := publicAddress(*intent.Route, router, cloudflare)
	if problem != "" {
		return warning + ", as soon as its address works. " + problem
	}
	return warning + ". Its address is " + address
}

// publicAddress returns where the internet finds a public workload, or what is missing.
func publicAddress(route model.Route, router *store.Node, cloudflare *pb.Cloudflare) (address, problem string) {
	if router == nil {
		return "", "No node runs the router. Set `router` in the agent.yaml of one node."
	}
	if route.PublicHost != "" {
		if problem := hostProblem(route.PublicHost, router, cloudflare); problem != "" {
			return "", problem
		}
		return "https://" + route.PublicHost, ""
	}
	if address := funnelURL(route.PublicPort, router); address != "" {
		return address, ""
	}
	return "", fmt.Sprintf("Run `sudo firekeeper-agent-setup public %d` on %s.", route.PublicPort, router.Name)
}

func hostProblem(host string, router *store.Node, cloudflare *pb.Cloudflare) string {
	if cloudflare == nil {
		return "The controller has not reached Cloudflare yet."
	}
	if !cloudflare.GetConnected() || cloudflare.GetLeaving() {
		return "Run `fk cloudflare connect`."
	}
	index := slices.IndexFunc(cloudflare.GetNames(), func(name *pb.PublicName) bool { return name.GetHost() == host })
	switch {
	case index >= 0 && cloudflare.GetNames()[index].GetProblem() != "":
		return cloudflare.GetNames()[index].GetProblem()
	case index < 0 && cloudflare.GetProblem() != "":
		return cloudflare.GetProblem() + "."
	case domainOf(host, cloudflare.GetDomains()) == "":
		return "No domain of the API key contains " + host + "."
	case index < 0:
		return "Firekeeper creates the name in Cloudflare."
	case !cloudflare.GetOnline():
		return "Run `sudo firekeeper-agent-setup cloudflare` on " + router.Name + "."
	}
	return ""
}

// funnelURL is empty while the router does not publish the port.
func funnelURL(port uint16, router *store.Node) string {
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
