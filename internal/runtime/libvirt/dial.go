package libvirt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/digitalocean/go-libvirt"

	"github.com/kodykebab/firekeeper/internal/libvirtsocket"
	"github.com/kodykebab/firekeeper/internal/model"
)

// addressTimeout limits one attempt, because an old address does not answer at all.
const addressTimeout = 3 * time.Second

// Dial connects to a TCP port of a running domain.
func (d *Driver) Dial(ctx context.Context, id string, port uint16) (net.Conn, error) {
	addresses, err := d.addresses(ctx, id)
	if err != nil {
		return nil, err
	}
	failure := errors.New("libvirt knows no address of the VM")
	for _, address := range addresses {
		dialer := net.Dialer{Timeout: addressTimeout}
		connection, err := dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(address, port).String())
		if err == nil {
			return connection, nil
		}
		failure = err
	}
	return nil, failure
}

// addresses returns where the network cards of a running domain answer. It does not ask the
// guest agent, because the guest could then send the connection to any host.
func (d *Driver) addresses(ctx context.Context, id string) ([]netip.Addr, error) {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	domain, err := lookup(client, id)
	if err != nil {
		return nil, err
	}
	instance, err := observe(client, domain, id)
	if err != nil {
		return nil, err
	}
	if instance.State != model.ObservedRunning {
		return nil, fmt.Errorf("the VM does not run: %s", instance.RawState)
	}
	for _, source := range []libvirt.DomainInterfaceAddressesSource{libvirt.DomainInterfaceAddressesSrcLease, libvirt.DomainInterfaceAddressesSrcArp} {
		interfaces, err := client.DomainInterfaceAddresses(domain, uint32(source), 0)
		if err != nil {
			return nil, err
		}
		if found := usable(interfaces); len(found) > 0 {
			return found, nil
		}
	}
	return nil, nil
}

func usable(interfaces []libvirt.DomainInterface) []netip.Addr {
	var addresses []netip.Addr
	for _, card := range interfaces {
		for _, item := range card.Addrs {
			if address, err := netip.ParseAddr(item.Addr); err == nil && address.IsGlobalUnicast() {
				addresses = append(addresses, address)
			}
		}
	}
	return addresses
}
