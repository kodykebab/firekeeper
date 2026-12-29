package transport

import (
	"net"
	"net/netip"
)

// netBirdInterface is the default name that NetBird gives to its network interface on Linux.
const netBirdInterface = "wt0"

// NetBird returns the address of this host in its NetBird network. It is not valid on a host outside of one.
func NetBird() netip.Prefix {
	card, err := net.InterfaceByName(netBirdInterface)
	if err != nil {
		return netip.Prefix{}
	}
	networks, err := card.Addrs()
	if err != nil {
		return netip.Prefix{}
	}
	for _, network := range networks {
		if prefix, err := netip.ParsePrefix(network.String()); err == nil && prefix.Addr().Is4() && Private(prefix.Addr()) {
			return prefix
		}
	}
	return netip.Prefix{}
}
