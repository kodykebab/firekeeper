package container

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// DialCommand is the hidden command of the agent that runs RunDialHelper.
const DialCommand = "dial-in-namespace"

// Dial connects to a TCP port of a running container.
func (d *Driver) Dial(ctx context.Context, id string, port uint16) (net.Conn, error) {
	before, err := d.running(ctx, id)
	if err != nil {
		return nil, err
	}
	if before.HostConfig.NetworkMode.IsHost() {
		return new(net.Dialer).DialContext(ctx, "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port).String())
	}
	rootless, err := d.isRootless()
	if err != nil {
		return nil, err
	}
	address := containerAddress(before)
	if !rootless {
		if !address.IsValid() {
			return nil, errors.New("the container has no network address")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", netip.AddrPortFrom(address, port).String())
	}
	if !address.IsValid() {
		// A container with its own user-mode network has no address outside its namespace.
		address = netip.MustParseAddr("127.0.0.1")
	}
	connection, err := dialInNamespace(ctx, before.State.Pid, netip.AddrPortFrom(address, port))
	if err != nil {
		return nil, err
	}
	// The process ID can belong to another process when the container ended in between.
	after, err := d.running(ctx, id)
	if err == nil && (after.State.Pid != before.State.Pid || after.State.StartedAt != before.State.StartedAt) {
		err = errors.New("the container restarted during the connection")
	}
	if err != nil {
		connection.Close()
		return nil, err
	}
	return connection, nil
}

// isRootless reads the owner of the socket. The runtime itself knows it too, but a busy Podman
// needs longer for that answer than a health check may take.
func (d *Driver) isRootless() (bool, error) {
	var socket syscall.Stat_t
	if err := syscall.Stat(strings.TrimPrefix(d.client.DaemonHost(), "unix://"), &socket); err != nil {
		return false, fmt.Errorf("read the owner of the runtime socket: %w", err)
	}
	return socket.Uid != 0, nil
}

func (d *Driver) running(ctx context.Context, id string) (container.InspectResponse, error) {
	result, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return container.InspectResponse{}, err
	}
	details := result.Container
	labels := details.Config.Labels
	helps := labels[labelCopy] == d.authority || labels[labelPhase] == d.authority
	if existing := d.existing.Load(); !d.created(details) && !helps && (existing == nil || !slices.Contains(*existing, id)) {
		return details, errors.New("the container does not belong to this authority")
	}
	if !details.State.Running || details.State.Pid <= 0 {
		return details, errors.New("the container does not run")
	}
	return details, nil
}

func containerAddress(details container.InspectResponse) netip.Addr {
	for _, network := range details.NetworkSettings.Networks {
		if network.IPAddress.IsValid() {
			return network.IPAddress
		}
	}
	return netip.Addr{}
}

// dialInNamespace starts this program inside the user and network namespace of a process. The
// host cannot reach the network of a rootless container. The helper sends the connected socket
// back and ends.
func dialInNamespace(ctx context.Context, processID int, address netip.AddrPort) (net.Conn, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(pair[0])
	syscall.CloseOnExec(pair[1])
	mine, theirs := os.NewFile(uintptr(pair[0]), "dial"), os.NewFile(uintptr(pair[1]), "helper")
	defer mine.Close()
	defer theirs.Close()

	helper := exec.CommandContext(ctx, "nsenter", "--user", "--net", "--preserve-credentials", "--target", strconv.Itoa(processID),
		"--", program, DialCommand, address.String())
	helper.ExtraFiles = []*os.File{theirs}
	if output, err := helper.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("connect to port %d of the container: %s", address.Port(), strings.TrimSpace(string(output)))
	}
	return receiveConnection(mine)
}

func receiveConnection(from *os.File) (net.Conn, error) {
	control := make([]byte, syscall.CmsgSpace(4))
	_, length, _, _, err := syscall.Recvmsg(int(from.Fd()), make([]byte, 1), control, 0)
	if err != nil {
		return nil, err
	}
	messages, err := syscall.ParseSocketControlMessage(control[:length])
	if err != nil || len(messages) != 1 {
		return nil, errors.Join(errors.New("the helper sent no connection"), err)
	}
	descriptors, err := syscall.ParseUnixRights(&messages[0])
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(descriptors[0]), "container")
	defer file.Close()
	return net.FileConn(file)
}

// RunDialHelper runs in the namespaces of a container. It connects to the address and sends the
// socket through file descriptor 3.
func RunDialHelper(address string) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	// The parent ends this process when its context ends.
	connection, err := net.DialTCP("tcp", nil, net.TCPAddrFromAddrPort(target))
	if err != nil {
		return err
	}
	file, err := connection.File()
	if err != nil {
		return err
	}
	return syscall.Sendmsg(3, []byte{0}, syscall.UnixRights(int(file.Fd())), nil, 0)
}
