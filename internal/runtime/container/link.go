package container

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

const (
	// LinkCommand is the command of the agent that runs in the container of a link.
	LinkCommand = "link"

	labelLink       = "io.firekeeper.link"
	labelLinkName   = "io.firekeeper.link.name"
	linkMemory      = 64 << 20
	linkDirectory   = "/link"
	linkDialTimeout = 5 * time.Second
	linkConnections = 256
)

// KeepLinks implements runtime.Containers.
func (d *Driver) KeepLinks(ctx context.Context, wanted []runtime.Link) error {
	d.networks.Lock()
	defer d.networks.Unlock()
	present, err := d.linkContainers(ctx)
	if err != nil {
		return err
	}
	missing := slices.Clone(wanted)
	var problems []error
	for _, item := range present {
		index := slices.IndexFunc(missing, func(link runtime.Link) bool { return linkKey(link) == item.Labels[labelLinkName] })
		if index >= 0 && item.State == container.StateRunning {
			missing = slices.Delete(missing, index, index+1)
			continue
		}
		stack, _, _ := strings.Cut(item.Labels[labelLinkName], "/")
		problems = append(problems, d.removeHelper(ctx, item.ID), d.removeNetworks(ctx, stack))
	}
	for _, link := range missing {
		if err := d.startLink(ctx, link); err != nil {
			problems = append(problems, fmt.Errorf("start the link %s of %s: %w", link.Name, link.Stack, err))
		}
	}
	for _, link := range wanted {
		members, err := d.stackMembers(ctx, link.Stack)
		if err != nil {
			return errors.Join(append(problems, err)...)
		}
		problems = append(problems, d.connectRunning(ctx, link.Stack, members))
	}
	return errors.Join(problems...)
}

// linkKey also has the port and the directory, so a change makes a new container.
func linkKey(link runtime.Link) string {
	return fmt.Sprintf("%s/%s:%d:%s", link.Stack, link.Name, link.Port, path.Base(link.Directory))
}

func (d *Driver) linkContainers(ctx context.Context) ([]container.Summary, error) {
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelLink+"="+d.authority)})
	return list.Items, err
}

// hasLinks reports whether a stack has a container for a link.
func (d *Driver) hasLinks(ctx context.Context, stack string) (bool, error) {
	present, err := d.linkContainers(ctx)
	return slices.ContainsFunc(present, func(item container.Summary) bool { return strings.HasPrefix(item.Labels[labelLinkName], stack+"/") }), err
}

func (d *Driver) startLink(ctx context.Context, link runtime.Link) error {
	if err := d.ensureHelperImage(ctx); err != nil {
		return err
	}
	name := stackNetwork(link.Stack)
	if err := d.ensureNetwork(ctx, name, true); err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	created, err := d.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: helperImage, Entrypoint: []string{"/firekeeper-agent", LinkCommand, strconv.Itoa(int(link.Port))}, User: "65534:65534",
			Labels: map[string]string{labelHelper: d.authority, labelLink: d.authority, labelLinkName: linkKey(link)},
		},
		HostConfig: &container.HostConfig{
			Mounts: []mount.Mount{
				{Type: mount.TypeBind, Source: program, Target: "/firekeeper-agent", ReadOnly: true},
				{Type: mount.TypeBind, Source: link.Directory, Target: linkDirectory, ReadOnly: true},
			},
			NetworkMode: container.NetworkMode(name), ReadonlyRootfs: true, CapDrop: []string{"ALL"},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			SecurityOpt:   []string{"label=disable", "no-new-privileges"},
			Sysctls:       map[string]string{"net.ipv4.ip_unprivileged_port_start": "0"},
			LogConfig:     container.LogConfig{Type: "none"},
			Resources:     container.Resources{Memory: linkMemory, MemorySwap: linkMemory},
		},
		NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{name: {Aliases: []string{link.Name}}}},
	})
	if err != nil {
		return err
	}
	_, err = d.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
	return err
}

// RunLink passes each connection to the agent. It runs in the container of a link until the context ends.
func RunLink(ctx context.Context, port string) error {
	address, err := ownAddress()
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort(address.String(), port))
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	slots := make(chan struct{}, linkConnections)
	for {
		slots <- struct{}{} // more connections wait in the queue of the kernel
		connection, err := listener.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer func() { <-slots }()
			defer connection.Close()
			agent, err := net.DialTimeout("unix", path.Join(linkDirectory, runtime.LinkSocket), linkDialTimeout)
			if err != nil {
				return // the agent restarts
			}
			tunnel.Join(connection, agent)
		}()
	}
}

// ownAddress returns the address of this container in the network of the stack, which is its only one.
func ownAddress() (netip.Addr, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Addr{}, err
	}
	for _, address := range addresses {
		if prefix, err := netip.ParsePrefix(address.String()); err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
			return prefix.Addr(), nil
		}
	}
	return netip.Addr{}, errors.New("this container has no private address")
}
