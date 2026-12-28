// Package wake finds the network card of this host and wakes other hosts with Wake-on-LAN packets.
package wake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	port         = "9"
	sendInterval = 5 * time.Second
	sendTimeout  = 2 * time.Second
)

// Send sends one packet to the network of the card. Nobody confirms it.
func Send(ctx context.Context, card model.NetworkCard) error {
	target, err := broadcast(card.Network)
	if err != nil {
		return err
	}
	if len(card.Address) != 6 {
		return errors.New("only an Ethernet card can get a Wake-on-LAN packet")
	}
	dialer := net.Dialer{Timeout: sendTimeout}
	connection, err := dialer.DialContext(ctx, "udp4", net.JoinHostPort(target.String(), port))
	if err != nil {
		return fmt.Errorf("send a Wake-on-LAN packet: %w", err)
	}
	defer connection.Close()
	_, err = connection.Write(append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(card.Address, 16)...))
	return err
}

// Keep sends packets until the context ends, because each one can be lost.
func Keep(ctx context.Context, send func(context.Context)) {
	ticker := time.NewTicker(sendInterval)
	defer ticker.Stop()
	for {
		send(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func broadcast(network netip.Prefix) (netip.Addr, error) {
	if !network.IsValid() || !network.Addr().Is4() || !network.Addr().IsPrivate() || network.Bits() == 0 || network.Bits() > 30 {
		return netip.Addr{}, fmt.Errorf("%s is not a private IPv4 network", network)
	}
	address := network.Masked().Addr().As4()
	for bit := network.Bits(); bit < 32; bit++ {
		address[bit/8] |= 0x80 >> (bit % 8)
	}
	return netip.AddrFrom4(address), nil
}

// Card returns the card with this address of the host.
func Card(address string) (model.NetworkCard, error) {
	wanted, err := netip.ParseAddr(address)
	if err != nil {
		return model.NetworkCard{}, err
	}
	cards, err := net.Interfaces()
	if err != nil {
		return model.NetworkCard{}, err
	}
	for _, card := range cards {
		networks, err := card.Addrs()
		if err != nil || len(card.HardwareAddr) != 6 {
			continue
		}
		for _, network := range networks {
			if prefix, err := netip.ParsePrefix(network.String()); err == nil && prefix.Addr() == wanted {
				return model.NetworkCard{Address: card.HardwareAddr, Network: prefix}, nil
			}
		}
	}
	return model.NetworkCard{}, fmt.Errorf("no Ethernet card has the address %s", address)
}
