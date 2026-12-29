package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

const (
	// bridgePrefix starts the name of each bridge that the firewall rules cover.
	bridgePrefix = "fkapp-"
	// firewallInterval limits how long the rules are absent after another program removed them.
	firewallInterval = 30 * time.Second
)

// privateNetworks are the addresses that an isolated container cannot reach. The last one is multicast and broadcast.
var privateNetworks = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3",
}

// stackNetwork connects all containers of a stack. It leads nowhere else.
func stackNetwork(stack string) string { return "fk-" + stack }

// isolatedNetwork leads the isolated containers of a stack to the internet.
func isolatedNetwork(stack string) string { return "fk-" + stack + ".isolated" }

// ensureNetwork creates a network, unless it exists. The caller holds the lock of the networks.
func (d *Driver) ensureNetwork(ctx context.Context, name string, internal bool) error {
	own, err := d.ownNetworks(ctx)
	if err != nil || slices.Contains(own, name) {
		return err
	}
	// Two runtimes on one host can have a stack with the same name.
	sum := sha256.Sum256([]byte(d.authority + "/" + name))
	_, err = d.client.NetworkCreate(ctx, name, client.NetworkCreateOptions{
		Driver: "bridge", Internal: internal, Labels: map[string]string{labelAuthority: d.authority},
		Options: map[string]string{"com.docker.network.bridge.name": bridgePrefix + hex.EncodeToString(sum[:4])},
	})
	return err
}

func (d *Driver) ownNetworks(ctx context.Context) ([]string, error) {
	list, err := d.client.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("label", labelAuthority+"="+d.authority)})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	return names, nil
}

// joinStack connects the containers of a stack when one of them is isolated. The last one that starts
// finds all others, so the order does not matter. A frozen one joins when it thaws, because Podman only notes
// the network of a frozen container.
func (d *Driver) joinStack(ctx context.Context, details container.InspectResponse) error {
	d.networks.Lock()
	defer d.networks.Unlock()
	stack, _, _ := strings.Cut(details.Config.Labels[labelName], "/")
	members, err := d.stackMembers(ctx, stack)
	if err != nil {
		return err
	}
	isolated := slices.ContainsFunc(members, func(member container.Summary) bool { return member.Labels[labelIsolated] != "" })
	alone := !slices.ContainsFunc(members, func(member container.Summary) bool {
		return member.Labels[labelName] != details.Config.Labels[labelName]
	})
	linked, err := d.hasLinks(ctx, stack)
	if err != nil {
		return err
	}
	if !linked && (!isolated || alone) {
		return nil
	}
	if err := d.ensureNetwork(ctx, stackNetwork(stack), true); err != nil {
		return err
	}
	if err := d.connect(ctx, stack, details.ID, details.Config.Labels[labelName]); err != nil {
		return err
	}
	return d.connectRunning(ctx, stack, members)
}

// connectRunning connects the running containers of a stack to its network, which exists. The caller holds the lock of the
// networks.
func (d *Driver) connectRunning(ctx context.Context, stack string, members []container.Summary) error {
	for _, member := range members {
		if member.State != container.StateRunning {
			continue
		}
		if err := d.connect(ctx, stack, member.ID, member.Labels[labelName]); err != nil {
			return err
		}
	}
	return nil
}

func (d *Driver) connect(ctx context.Context, stack, id, label string) error {
	name, workload := stackNetwork(stack), strings.TrimPrefix(label, stack+"/")
	result, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	if _, connected := result.Container.NetworkSettings.Networks[name]; connected {
		return nil
	}
	_, err = d.client.NetworkConnect(ctx, name, client.NetworkConnectOptions{
		Container: id, EndpointConfig: &network.EndpointSettings{Aliases: []string{workload}},
	})
	if err != nil {
		return fmt.Errorf("connect %s to the network of its stack: %w", label, err)
	}
	return nil
}

func (d *Driver) stackMembers(ctx context.Context, stack string) ([]container.Summary, error) {
	filters := client.Filters{}.Add("label", labelAuthority+"="+d.authority)
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list.Items, func(item container.Summary) bool {
		return !strings.HasPrefix(item.Labels[labelName], stack+"/")
	}), nil
}

// removeNetworks removes the networks of a stack that has no container and no link any more. The caller holds the lock of the networks.
func (d *Driver) removeNetworks(ctx context.Context, stack string) error {
	own, err := d.ownNetworks(ctx)
	if err != nil {
		return err
	}
	own = slices.DeleteFunc(own, func(name string) bool { return name != stackNetwork(stack) && name != isolatedNetwork(stack) })
	if len(own) == 0 {
		return nil
	}
	if members, err := d.stackMembers(ctx, stack); err != nil || len(members) > 0 {
		return err
	}
	if linked, err := d.hasLinks(ctx, stack); err != nil || linked {
		return err
	}
	for _, name := range own {
		if _, removeErr := d.client.NetworkRemove(ctx, name, client.NetworkRemoveOptions{}); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

// isolate blocks the private addresses for a container that does not run yet.
func (d *Driver) isolate(ctx context.Context, id string) error {
	rootless, err := d.isRootless()
	if err != nil {
		return err
	}
	if rootless {
		err = d.blockRoutes(ctx, id)
	} else {
		err = loadFirewall(ctx)
	}
	if err != nil {
		return fmt.Errorf("this host cannot keep the container away from the local network: %w", err)
	}
	return nil
}

// blockRoutes gives the container its network before its first process runs, and removes the way to the private
// addresses. The process has no right to change the routes. They last until the container ends.
func (d *Driver) blockRoutes(ctx context.Context, id string) error {
	response, err := d.request(ctx, http.MethodPost, "/v4.0.0/libpod/containers/"+id+"/init", nil)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusNotModified {
		return fmt.Errorf("prepare the container: %s", response.Status)
	}
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	if details.Container.State.Pid <= 0 {
		return errors.New("the prepared container has no process")
	}
	var routes strings.Builder
	for _, blocked := range privateNetworks {
		fmt.Fprintf(&routes, "route replace prohibit %s\n", blocked)
	}
	return runWithInput(ctx, routes.String(), "nsenter", "--user", "--net", "--preserve-credentials",
		"--target", strconv.Itoa(details.Container.State.Pid), "--", "ip", "-batch", "-")
}

// keepFirewall loads the rules again while an isolated container exists. Another program can remove them, and
// the name servers of the host can change.
func (d *Driver) keepFirewall(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, firewallInterval)
	defer cancel()
	if rootless, err := d.isRootless(); err != nil || rootless {
		return err
	}
	own, err := d.ownNetworks(ctx)
	if err != nil || len(own) == 0 {
		return err
	}
	return loadFirewall(ctx)
}

func loadFirewall(ctx context.Context) error {
	servers, err := nameServers("/etc/resolv.conf", "/run/systemd/resolve/resolv.conf")
	if err != nil {
		return err
	}
	return runWithInput(ctx, firewall(servers), "nft", "-f", "-")
}

// firewall returns rules that replace each older version in one step. They touch only the bridges of Firekeeper,
// and all agents of a host write the same ones. Podman forgets its own separation of two networks after a restart
// of a container, so the rules also separate the stacks.
func firewall(nameServers []string) string {
	allowed := ""
	if len(nameServers) > 0 {
		// Docker asks a name server in the local network from inside the container.
		allowed = "ip daddr { " + strings.Join(nameServers, ", ") + " } meta l4proto { tcp, udp } th dport 53 accept"
	}
	return fmt.Sprintf(`table ip firekeeper
delete table ip firekeeper
table ip firekeeper {
	chain forward {
		type filter hook forward priority filter - 10
		iifname != "%[1]s*" accept
		ct state established,related accept
		fib daddr . iif oif exists accept comment "the same bridge"
		%[2]s
		ip daddr { %[3]s } reject with icmp admin-prohibited
	}
	chain input {
		type filter hook input priority filter - 10
		iifname != "%[1]s*" accept
		ct state established,related accept
		meta l4proto { tcp, udp } th dport 53 accept
		reject with icmp admin-prohibited
	}
}
table ip6 firekeeper
delete table ip6 firekeeper
table ip6 firekeeper {
	chain forward {
		type filter hook forward priority filter - 10
		iifname "%[1]s*" reject
	}
	chain input {
		type filter hook input priority filter - 10
		iifname "%[1]s*" reject
	}
}
`, bridgePrefix, allowed, strings.Join(privateNetworks, ", "))
}

// nameServers returns the IPv4 name servers outside this host.
func nameServers(paths ...string) ([]string, error) {
	var servers []string
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(content)) {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[0] != "nameserver" {
				continue
			}
			address, err := netip.ParseAddr(fields[1])
			if err == nil && address.Is4() && !address.IsLoopback() && !slices.Contains(servers, address.String()) {
				servers = append(servers, address.String())
			}
		}
	}
	return servers, nil
}

func runWithInput(ctx context.Context, input, program string, arguments ...string) error {
	command := exec.CommandContext(ctx, program, arguments...)
	command.Stdin = strings.NewReader(input)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", program, err, bytes.TrimSpace(output))
	}
	return nil
}
