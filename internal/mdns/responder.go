// Package mdns gives names that end in ".local" to one address of this host, as RFC 6762 describes.
package mdns

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	port = 5353
	// step is the time between two probes and between two announcements.
	step          = 250 * time.Millisecond
	probes        = 3
	announcements = 2
	conflictPause = time.Minute
	restartPause  = 30 * time.Second
	deviceCheck   = 10 * time.Second
	maximumPacket = 9000
)

var group = netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 251}), port)

// Responder announces names and answers questions about them.
type Responder struct {
	address netip.Addr
	log     *slog.Logger
	changed chan struct{}

	mutex  sync.Mutex
	wanted []string
}

// New returns a responder for an IPv4 address of this host.
func New(address netip.Addr, log *slog.Logger) *Responder {
	return &Responder{address: address, log: log, changed: make(chan struct{}, 1)}
}

// SetNames replaces the names.
func (r *Responder) SetNames(names []string) {
	r.mutex.Lock()
	r.wanted = slices.Clone(names)
	r.mutex.Unlock()
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// Run works until the context ends. Then it takes the names back.
func (r *Responder) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := r.serve(ctx); err != nil && ctx.Err() == nil {
			r.log.Error("the names in .local do not work", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(restartPause):
		}
	}
}

type packet struct {
	from    netip.AddrPort
	content []byte
}

func (r *Responder) serve(ctx context.Context) error {
	device, network, err := deviceOf(r.address)
	if err != nil {
		return err
	}
	socket, err := open(device)
	if err != nil {
		return err
	}
	defer socket.Close()
	packets, failed := make(chan packet), make(chan error, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		buffer := make([]byte, maximumPacket)
		for {
			size, from, err := socket.ReadFrom(buffer)
			if err != nil {
				failed <- err
				return
			}
			select {
			case packets <- packet{from.(*net.UDPAddr).AddrPort(), slices.Clone(buffer[:size])}:
			case <-done:
				return
			}
		}
	}()
	owner := &owner{address: r.address, network: network, log: r.log, names: map[string]*name{}, send: func(message dnsmessage.Message, to netip.AddrPort) {
		content, err := message.Pack()
		if err == nil {
			_, err = socket.WriteTo(content, net.UDPAddrFromAddrPort(to))
		}
		if err != nil {
			// The network can be away for a moment. The devices ask again.
			r.log.Debug("a name was not sent", "error", err)
		}
	}}
	defer owner.want(nil)
	owner.want(r.names())
	ticker := time.NewTicker(step)
	defer ticker.Stop()
	check := time.NewTicker(deviceCheck)
	defer check.Stop()
	for {
		select {
		case <-r.changed:
			owner.want(r.names())
		case received := <-packets:
			owner.receive(received)
		case now := <-ticker.C:
			owner.tick(now)
		case <-check.C:
			// The socket gets no error and no packets when its device is replaced, such as a bridge that starts again.
			present, _, err := deviceOf(r.address)
			if err == nil && present.Index != device.Index {
				err = errors.New("the network device was replaced")
			}
			if err != nil {
				return err
			}
		case err := <-failed:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *Responder) names() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.wanted
}
