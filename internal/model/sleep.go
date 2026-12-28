package model

import (
	"bytes"
	"net/netip"
	"time"
)

// HostSleep says when a host sleeps. The zero value means never.
type HostSleep struct {
	// After is how long nobody must need the host.
	After time.Duration `json:"after,omitempty"`
	// Ignored names containers and VMs that Firekeeper does not manage, and that may run.
	Ignored []string `json:"ignored,omitempty"`
}

// NetworkCard is where a Wake-on-LAN packet for a host must arrive.
type NetworkCard struct {
	// Address is the hardware address.
	Address []byte `json:"address"`
	// Network is the address of the host with the length of its network.
	Network netip.Prefix `json:"network"`
}

// IsZero reports whether the host has no address in a LAN.
func (c NetworkCard) IsZero() bool { return len(c.Address) == 0 }

// Equal reports whether both are the same card. Its IP address can change.
func (c NetworkCard) Equal(other NetworkCard) bool { return bytes.Equal(c.Address, other.Address) }

// Near reports whether both cards seem to be in the same LAN. Only a wake test proves it.
func (c NetworkCard) Near(other NetworkCard) bool {
	return !c.IsZero() && !other.IsZero() && c.Network.Masked() == other.Network.Masked()
}

// WakeTest is the last test that suspended a host and woke it.
type WakeTest struct {
	At   time.Time     `json:"at,omitzero"`
	Took time.Duration `json:"took,omitempty"`
	// Problem is empty for a test that passed.
	Problem string `json:"problem,omitempty"`
	// Card is the one that got the packets.
	Card NetworkCard `json:"card,omitzero"`
}

// Passed reports whether the test proves that packets to this card wake the host.
func (t WakeTest) Passed(card NetworkCard) bool {
	return !t.At.IsZero() && t.Problem == "" && !card.IsZero() && t.Card.Equal(card)
}
