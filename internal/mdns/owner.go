package mdns

import (
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// owner holds the state of the names. Only one goroutine uses it.
type owner struct {
	address netip.Addr
	// network has the devices that may ask.
	network netip.Prefix
	log     *slog.Logger
	send    func(dnsmessage.Message, netip.AddrPort)
	names   map[string]*name
}

type name struct {
	// steps counts the probes and then the announcements. The name is ours after the last probe.
	steps int
	// takenUntil is set while another device has the name.
	takenUntil time.Time
}

func (n *name) ours() bool { return n.steps > probes && n.takenUntil.IsZero() }

// want replaces the names and takes back the ones that are gone.
func (o *owner) want(names []string) {
	for text, state := range o.names {
		if !slices.Contains(names, text) {
			if state.ours() {
				o.send(announcement(text, o.address, 0), group)
			}
			delete(o.names, text)
		}
	}
	for _, text := range names {
		if o.names[text] == nil {
			o.names[text] = &name{}
		}
	}
}

func (o *owner) tick(now time.Time) {
	for text, state := range o.names {
		if !state.takenUntil.IsZero() {
			if now.Before(state.takenUntil) {
				continue
			}
			*state = name{}
		}
		switch {
		case state.steps < probes:
			o.send(probe(text), group)
		case state.steps < probes+announcements:
			o.send(announcement(text, o.address, lifetimeSeconds), group)
		default:
			continue
		}
		state.steps++
	}
}

func (o *owner) receive(received packet) {
	from := netip.AddrPortFrom(received.from.Addr().Unmap(), received.from.Port())
	if !o.network.Contains(from.Addr()) {
		return
	}
	var message dnsmessage.Message
	if message.Unpack(received.content) != nil {
		return
	}
	if message.Response {
		o.checkConflict(message, from)
		return
	}
	for _, question := range message.Questions {
		state := o.names[nameOf(question.Name)]
		if state == nil || !state.ours() || question.Class&^uniqueBit != dnsmessage.ClassINET {
			continue
		}
		legacy, to := from.Port() != port, group
		if legacy || question.Class&uniqueBit != 0 {
			to = from
		}
		o.send(answer(message, question, o.address, legacy), to)
	}
}

// checkConflict gives a name up when another device already uses it.
func (o *owner) checkConflict(message dnsmessage.Message, from netip.AddrPort) {
	for text, address := range addressesOf(message) {
		state := o.names[text]
		if state == nil || address == o.address || !state.takenUntil.IsZero() {
			continue
		}
		o.log.Error("another device already uses the name of a route", "name", text, "device", from.Addr().String())
		state.takenUntil = time.Now().Add(conflictPause)
	}
}
