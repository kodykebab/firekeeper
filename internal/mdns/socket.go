package mdns

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"

	"golang.org/x/net/ipv4"
	"golang.org/x/sys/unix"
)

// open returns a socket for the multicast group in the network of the address. The net package
// would listen on every address of the host. Only Linux can also send from such a socket, and the agent runs only there.
func open(address netip.Addr) (net.PacketConn, netip.Prefix, error) {
	device, network, err := deviceOf(address)
	if err != nil {
		return nil, network, err
	}
	descriptor, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, network, err
	}
	unix.CloseOnExec(descriptor)
	file := os.NewFile(uintptr(descriptor), "mdns")
	defer file.Close()
	// Another service of the host, such as Avahi, can use the same port.
	err = errors.Join(
		unix.SetsockoptInt(descriptor, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1), unix.SetsockoptInt(descriptor, unix.SOL_SOCKET, unix.SO_REUSEPORT, 1),
		unix.SetNonblock(descriptor, true),
	)
	if err == nil {
		err = unix.Bind(descriptor, &unix.SockaddrInet4{Port: port, Addr: group.Addr().As4()})
	}
	if err != nil {
		return nil, network, fmt.Errorf("open the port for multicast DNS: %w", err)
	}
	socket, err := net.FilePacketConn(file)
	if err != nil {
		return nil, network, err
	}
	multicast := ipv4.NewPacketConn(socket)
	err = errors.Join(
		multicast.JoinGroup(device, net.UDPAddrFromAddrPort(group)), multicast.SetMulticastInterface(device),
		// The programs of this host ask too.
		multicast.SetMulticastLoopback(true), multicast.SetMulticastTTL(255),
	)
	if err != nil {
		return nil, network, errors.Join(err, socket.Close())
	}
	return socket, network, nil
}

func deviceOf(address netip.Addr) (*net.Interface, netip.Prefix, error) {
	devices, err := net.Interfaces()
	if err != nil {
		return nil, netip.Prefix{}, err
	}
	for _, device := range devices {
		addresses, err := device.Addrs()
		if err != nil {
			continue // the device just disappeared
		}
		for _, candidate := range addresses {
			if network, err := netip.ParsePrefix(candidate.String()); err == nil && network.Addr() == address {
				return &device, network.Masked(), nil
			}
		}
	}
	return nil, netip.Prefix{}, fmt.Errorf("this host does not have the address %s", address)
}
