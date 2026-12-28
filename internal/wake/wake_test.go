package wake

import (
	"net/netip"
	"testing"
)

func TestBroadcast(t *testing.T) {
	for network, want := range map[string]string{
		"192.168.1.20/24": "192.168.1.255",
		"10.1.2.3/20":     "10.1.15.255",
		"172.16.0.9/30":   "172.16.0.11",
		"10.0.0.1/8":      "10.255.255.255",
	} {
		if got, err := broadcast(netip.MustParsePrefix(network)); err != nil || got.String() != want {
			t.Errorf("%s: got %s, %v, want %s", network, got, err, want)
		}
	}
	// A wrong network from a node must not lead a packet to a stranger.
	for _, network := range []string{"203.0.113.7/24", "10.0.0.1/32", "fd00::1/64", "0.0.0.0/0"} {
		if got, err := broadcast(netip.MustParsePrefix(network)); err == nil {
			t.Errorf("%s leads to %s", network, got)
		}
	}
	if _, err := broadcast(netip.Prefix{}); err == nil {
		t.Error("an empty network has a broadcast address")
	}
}
