package main

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/remote"
)

// plan looks at every host before the first change.
func (u *upgrade) plan(ctx context.Context) error {
	if version == "development" {
		return usageError("this fk has no version. Use the fk from the packages")
	}
	me, err := read(ctx, u.identities.WhoAmI, &pb.WhoAmIRequest{})
	if err != nil {
		return err
	}
	if olderVersion(version, me.GetControllerVersion()) {
		return usageError("the controller has the newer version %s. Install the fk of that version", me.GetControllerVersion())
	}
	if err := u.look(ctx); err != nil {
		return err
	}
	for name := range u.ssh {
		if !slices.ContainsFunc(u.nodes, func(node *pb.Node) bool { return node.GetName() == name }) {
			return usageError("there is no node %s", name)
		}
	}
	if me.GetControllerVersion() != version {
		if err := u.planController(ctx, me.GetControllerVersion()); err != nil {
			return err
		}
	}
	for _, node := range u.nodes {
		if node.GetAgentVersion() == version {
			continue
		}
		step := upgradeStep{node: node.GetName(), from: node.GetAgentVersion(), host: u.hostOf(node)}
		err := u.prepare(ctx, &step, hostsOf(node.GetAddresses()), agentProgram)
		if err != nil && node.GetConnectivity() != pb.Connectivity_CONNECTIVITY_ONLINE {
			fmt.Printf("%s stays as it is: %v\n", node.GetName(), err)
			u.skipped = append(u.skipped, node.GetName())
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w\nNothing changed. --ssh %s=USER@ADDRESS sets another SSH destination", node.GetName(), err, node.GetName())
		}
		u.steps = append(u.steps, step)
	}
	return nil
}

// look saves the nodes and the workloads that work now.
func (u *upgrade) look(ctx context.Context) error {
	nodes, err := read(ctx, u.client.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return err
	}
	for index, node := range nodes.GetNodes() {
		if node.GetConnectivity() != pb.Connectivity_CONNECTIVITY_SLEEPING || node.GetSleep().GetAfter() == nil {
			continue
		}
		fmt.Printf("%s: waking the host\n", node.GetName())
		if awake, err := u.wakeHost(ctx, node.GetName()); err != nil {
			fmt.Printf("%s: %v\n", node.GetName(), err)
		} else {
			nodes.Nodes[index] = awake
		}
	}
	u.nodes = slices.DeleteFunc(nodes.GetNodes(), func(node *pb.Node) bool { return !node.GetApproved() })
	slices.SortFunc(u.nodes, func(a, b *pb.Node) int { return cmp.Compare(a.GetName(), b.GetName()) })
	workloads, err := read(ctx, u.workloads.List, &pb.WorkloadServiceListRequest{})
	if err != nil {
		return err
	}
	u.before = slices.DeleteFunc(workloads.GetWorkloads(), func(workload *pb.Workload) bool { return !works(workload) })
	return nil
}

func (u *upgrade) planController(ctx context.Context, from string) error {
	saved, err := remote.Load(filepath.Join(u.home, controllerFile))
	if err != nil {
		return err
	}
	addresses := hostsOf(saved.Addresses)
	step := upgradeStep{from: from, host: u.controllerHost(addresses)}
	if err := u.prepare(ctx, &step, addresses, controllerProgram, "firekeeper-cli"); err != nil {
		return fmt.Errorf("controller: %w\nNothing changed. --controller-ssh USER@ADDRESS sets another SSH destination. A controller without a package needs an upgrade by hand first", err)
	}
	u.steps = append(u.steps, step)
	return nil
}

func (u *upgrade) hostOf(node *pb.Node) host {
	if destination := u.ssh[node.GetName()]; destination != "" {
		return host{destination}
	}
	if isThisComputer(hostsOf(node.GetAddresses())) {
		return host{}
	}
	return host{node.GetName()}
}

func (u *upgrade) controllerHost(addresses []string) host {
	if u.controller != "" {
		return host{u.controller}
	}
	if isThisComputer(addresses) || len(addresses) == 0 {
		return host{}
	}
	for _, node := range u.nodes {
		if shareAddress(hostsOf(node.GetAddresses()), addresses) {
			return u.hostOf(node)
		}
	}
	return host{addresses[0]}
}

// prepare checks that this is the right host and that the packages for it exist.
func (u *upgrade) prepare(ctx context.Context, step *upgradeStep, addresses []string, programs ...string) error {
	facts, err := step.host.inspect(ctx)
	if err != nil {
		return err
	}
	if len(addresses) > 0 && !shareAddress(facts.addresses, addresses) {
		return fmt.Errorf("%s is another host. It does not have the address %s", step.host, strings.Join(addresses, " or "))
	}
	step.kind = facts.packages[programs[0]]
	if step.kind == "" {
		return fmt.Errorf("%s has no package %s", step.host, programs[0])
	}
	for _, program := range programs {
		path, err := u.findPackage(ctx, fmt.Sprintf("%s_%s_linux_%s.%s", program, version, facts.architecture, step.kind))
		if err != nil {
			return err
		}
		step.files = append(step.files, path)
	}
	return nil
}

func (u *upgrade) findPackage(ctx context.Context, name string) (path string, err error) {
	if u.packages != "" {
		path = filepath.Join(u.packages, name)
		_, err = os.Stat(path)
		return path, err
	}
	if u.release == nil {
		if u.release, err = openRelease(ctx, releasesURL, version, u.downloads, releaseKey); err != nil {
			return "", err
		}
	}
	return u.release.fetch(ctx, name)
}

// olderVersion compares only the three numbers. The builds between two releases have no order.
func olderVersion(a, b string) bool {
	numbers := func(text string) []int {
		parts := make([]int, 3)
		fmt.Sscanf(text, "%d.%d.%d", &parts[0], &parts[1], &parts[2])
		return parts
	}
	return slices.Compare(numbers(a), numbers(b)) < 0
}

// hostsOf removes the ports and the loopback addresses.
func hostsOf(addresses []string) []string {
	var hosts []string
	for _, address := range addresses {
		if parsed, err := netip.ParseAddrPort(address); err == nil && !parsed.Addr().IsLoopback() {
			hosts = append(hosts, parsed.Addr().String())
		}
	}
	return hosts
}

func shareAddress(some, others []string) bool {
	return slices.ContainsFunc(some, func(address string) bool { return slices.Contains(others, address) })
}

func isThisComputer(addresses []string) bool {
	mine, err := net.InterfaceAddrs()
	return err == nil && slices.ContainsFunc(mine, func(address net.Addr) bool {
		network, isNetwork := address.(*net.IPNet)
		return isNetwork && slices.Contains(addresses, network.IP.String())
	})
}
