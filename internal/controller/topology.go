package controller

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// A topology is a projection of one authorized snapshot. An edge needs both endpoints.
type topology struct {
	view   string
	items  map[string]*pb.MapItem
	result pb.ListTopologyResponse
}

func (s metricsService) ListTopology(ctx context.Context, request *connect.Request[pb.ListTopologyRequest]) (*connect.Response[pb.ListTopologyResponse], error) {
	g := topology{view: request.Msg.View, items: map[string]*pb.MapItem{}}
	var network netip.Prefix
	switch g.view {
	case "":
		g.view = "physical"
	case "network":
		network = transport.NetBird()
	case "physical", "storage", "health", "dependencies":
	default:
		return nil, invalid("choose physical, dependencies, network, storage or health")
	}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		facts, err := s.readClusterFacts(tx)
		if err != nil {
			return err
		}
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		var targets map[string]model.BackupTarget
		if g.view == "storage" {
			targets, err = s.backupTargets(tx)
			if err != nil {
				return err
			}
		}
		for _, node := range nodes {
			if !node.Approved || !callerOf(ctx).can(store.RoleViewer, node.ID, "") || g.view == "dependencies" {
				continue
			}
			live := s.fleet.node(node.ID)
			host := g.item("host", node.Name)
			host.State = strings.ToLower(strings.TrimPrefix(live.connectivity.String(), "CONNECTIVITY_"))
			host.Detail = strings.Join(live.reasons, ", ")
			host.MemoryBytes = node.Information.MemoryBytes
			if g.view == "health" && live.online() {
				row := &pb.NodeResources{}
				if err := s.sampleUsage(ctx, node.ID, row); err != nil {
					return err
				}
				host.CpuPercent, host.UsedBytes = row.CpuPercent, row.UsedBytes
				need, err := s.memoryNeed(ctx, tx, &stackPlan{node: node})
				if err != nil {
					return err
				}
				detail := "Memory headroom unknown"
				if need.total > 0 && len(need.unknown) == 0 && !need.missingPeak {
					detail = fmt.Sprintf("%d MiB after limits and reserve", need.freeBytes()>>20)
				}
				host.Detail = strings.TrimSpace(host.Detail + " " + detail)
			}
			if g.view == "network" {
				if node.Machine.ID != "" {
					g.connect(host.Id, "paired with", g.item("network", "Tailscale").Id)
				}
				for _, address := range node.Information.Addresses {
					addr, err := netip.ParseAddrPort(address)
					if err == nil && network.Contains(addr.Addr()) {
						g.connect(host.Id, "listens on", g.item("network", "NetBird").Id)
						break
					}
				}
			}
		}
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		for _, name := range names {
			stack, node, workloads, err := s.stack(ctx, tx, name, store.RoleViewer)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				continue
			}
			if err != nil {
				return err
			}
			app := g.item("stack", name)
			app.Stack = name
			g.connect("host/"+node.Name, "hosts", app.Id)
			for _, w := range workloads {
				g.workload(app, s.workloadView(node, w, facts), w.Intent, facts.router)
			}
			if g.view == "dependencies" || g.view == "network" {
				for _, link := range stack.Links {
					g.connect(app.Id, fmt.Sprintf("%s on %d", link.Name, link.Port), "workload/"+link.Stack+"/"+link.Workload)
				}
			}
			if g.view == "storage" {
				g.storage(stack, targets, nodes)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	g.result.Connections = slices.DeleteFunc(g.result.Connections, func(e *pb.MapConnection) bool { return g.items[e.Source] == nil || g.items[e.Target] == nil })
	return connect.NewResponse(&g.result), nil
}

func (g *topology) item(kind, name string) *pb.MapItem {
	id := kind + "/" + name
	if existing := g.items[id]; existing != nil {
		return existing
	}
	item := &pb.MapItem{Id: id, Name: name, Kind: kind}
	g.items[id] = item
	g.result.Items = append(g.result.Items, item)
	return item
}

func (g *topology) connect(source, relation, target string) {
	g.result.Connections = append(g.result.Connections, &pb.MapConnection{Source: source, Relation: relation, Target: target})
}

func (g *topology) workload(stack *pb.MapItem, w *pb.Workload, intent model.Intent, router *store.Node) {
	item := g.item("workload", w.Stack+"/"+w.Name)
	item.WorkloadId, item.Stack, item.MemoryBytes = w.Id, w.Stack, w.MemoryBytes
	item.State = strings.ToLower(strings.TrimPrefix(w.Summary.String(), "SUMMARY_"))
	item.Detail = w.Advice
	item.Kind = "container"
	switch {
	case intent.IsVM():
		item.Kind = "VM"
	case intent.Task != nil:
		item.Kind = "task"
	default:
		image, _, _ := strings.Cut(w.Image, "@")
		name, _, _ := strings.Cut(path.Base(image), ":")
		switch name {
		case "postgres", "redis", "valkey", "mysql", "mariadb", "mongo":
			item.Kind = "database"
		}
	}
	g.connect(stack.Id, "contains", item.Id)
	switch g.view {
	case "dependencies":
		for _, dep := range slices.Sorted(maps.Keys(intent.DependsOn)) {
			g.connect(item.Id, "needs "+strings.ToLower(string(intent.DependsOn[dep])), "workload/"+w.Stack+"/"+dep)
		}
	case "network":
		g.network(item, intent, w, router)
	case "storage":
		for _, v := range intent.Volumes {
			g.connect(item.Id, "uses", "volume/"+w.Stack+"/"+v.Name)
		}
	}
}

func (g *topology) network(item *pb.MapItem, intent model.Intent, w *pb.Workload, router *store.Node) {
	if r := intent.Route; r != nil {
		route := g.item("route", r.Host)
		route.WorkloadId, route.Stack, route.Detail = w.Id, w.Stack, w.Url
		g.connect(route.Id, fmt.Sprintf("routes to %d", r.Port), item.Id)
		if router != nil {
			g.connect("host/"+router.Name, "routes", route.Id)
		}
		if r.IsPublic() {
			provider := "Tailscale Funnel"
			if r.PublicHost != "" {
				provider = "Cloudflare"
			}
			name := w.PublicUrl
			if name == "" {
				name = provider + " · " + r.Host
			}
			endpoint := g.item("endpoint", name)
			endpoint.Detail = w.PublicProblem
			g.connect(g.item("network", provider).Id, "publishes", endpoint.Id)
			g.connect(endpoint.Id, "forwards to", route.Id)
		}
	}
	if intent.Container == nil {
		return
	}
	for _, p := range intent.Container.Ports {
		scope := "loopback"
		if p.LAN {
			scope = "LAN"
		}
		endpoint := g.item("port", fmt.Sprintf("%s · %s %d/%s", item.Name, scope, p.Host, p.Protocol))
		g.connect(endpoint.Id, fmt.Sprintf("forwards to %d", p.Container), item.Id)
	}
}

func (g *topology) storage(stack store.Stack, targets map[string]model.BackupTarget, nodes []store.Node) {
	for _, v := range stack.Volumes {
		item := g.item("volume", stack.Name+"/"+v.Name)
		item.Stack, item.Detail = stack.Name, v.Place()
		g.connect("stack/"+stack.Name, "owns", item.Id)
		if stack.Backup == nil || slices.Contains(stack.Backup.Exclude, v.Name) {
			continue
		}
		target := g.item("backup", stack.Backup.Target)
		g.connect(item.Id, "backs up to", target.Id)
	}
	if stack.Backup == nil {
		return
	}
	target := g.item("backup", stack.Backup.Target)
	switch t := targets[stack.Backup.Target]; {
	case t.S3 != nil:
		target.Detail = "S3"
	case t.SFTP != nil:
		target.Detail = "SFTP"
	case t.Directory != nil:
		for _, node := range nodes {
			if node.ID == t.Directory.NodeID {
				id := "host/" + node.Name
				if g.items[id] != nil && target.Detail == "" {
					target.Detail = "Directory on " + node.Name
					g.connect(id, "stores", target.Id)
				}
			}
		}
	}
	g.connect("stack/"+stack.Name, "backup policy", target.Id)
}
