// Package transport opens listeners and connections that only private networks can reach.
package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"
)

const (
	// PingInterval is the silence after which a side checks the connection.
	PingInterval = 10 * time.Second
	pingTimeout  = 10 * time.Second
	dialTimeout  = 10 * time.Second
	// dialLead is how long an address may try alone before the next one starts too.
	dialLead = 250 * time.Millisecond
	// MaximumMessage is the largest message that a side accepts.
	MaximumMessage = 1 << 20
)

// ErrPublicAddress means that a listener would be reachable from the internet.
var ErrPublicAddress = errors.New("firekeeper listens only on a private address")

var (
	// The shared address space of RFC 6598, which Tailscale uses.
	sharedAddresses    = netip.MustParsePrefix("100.64.0.0/10")
	tailnetAddressesV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

type listenerKey string

// WithListener reserves a bound socket for one Listen and returns a function to release it if unused.
func WithListener(ctx context.Context, listener *net.TCPListener) (context.Context, func()) {
	ready := make(chan net.Listener, 1)
	ready <- listener
	close(ready)
	return context.WithValue(ctx, listenerKey(listener.Addr().String()), ready), func() {
		if unused := <-ready; unused != nil {
			unused.Close()
		}
	}
}

// Listen opens a TCP listener on a private address.
func Listen(ctx context.Context, address string) (net.Listener, error) {
	parsed, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, fmt.Errorf("the listen address needs an IP address and a port: %w", err)
	}
	if !Private(parsed.Addr()) {
		return nil, fmt.Errorf("%w: %s", ErrPublicAddress, address)
	}
	if ready, ok := ctx.Value(listenerKey(address)).(chan net.Listener); ok {
		if listener := <-ready; listener != nil {
			return listener, nil
		}
	}
	var configuration net.ListenConfig
	return configuration.Listen(ctx, "tcp", address)
}

// Private reports whether an address belongs to this host, a LAN or a tailnet.
func Private(address netip.Addr) bool {
	address = address.Unmap()
	return address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || sharedAddresses.Contains(address)
}

// InTailnet reports whether an address can belong to a machine of a tailnet.
func InTailnet(address netip.Addr) bool {
	address = address.Unmap()
	return sharedAddresses.Contains(address) || tailnetAddressesV6.Contains(address)
}

// LANAddress returns the private address that this host uses to reach other networks.
func LANAddress() (string, error) {
	// A UDP connection sends nothing. It only selects the route.
	connection, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return "", fmt.Errorf("this host has no route to a network: %w", err)
	}
	defer connection.Close()
	address := connection.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	if !Private(address) {
		return "", fmt.Errorf("%w: %s", ErrPublicAddress, address)
	}
	return address.String(), nil
}

// NewServer returns an HTTP/2 server with mutual TLS.
func NewServer(handler http.Handler, configuration *tls.Config) *http.Server {
	server := &http.Server{
		Handler: handler, TLSConfig: configuration, Protocols: new(http.Protocols),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: PingInterval, PingTimeout: pingTimeout,
			// By default, one stream whose data nobody takes fills the buffer of its connection and stops the session.
			MaxReceiveBufferPerStream: 256 << 10, MaxReceiveBufferPerConnection: 4<<20 - 1,
		},
	}
	server.Protocols.SetHTTP2(true)
	return server
}

// NewClient returns an HTTP/2 client with mutual TLS. It ignores the host in a URL and uses Dial.
func NewClient(configuration *tls.Config, addresses []string) *http.Client {
	configuration = configuration.Clone()
	configuration.NextProtos = []string{"h2"}
	transport := &http.Transport{
		Protocols: new(http.Protocols), IdleConnTimeout: 2 * time.Minute,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return Dial(ctx, nil, addresses, configuration)
		},
		HTTP2: &http.HTTP2Config{SendPingTimeout: PingInterval, PingTimeout: pingTimeout},
	}
	transport.Protocols.SetHTTP2(true)
	return &http.Client{Transport: transport}
}

// DialFunc opens one connection, as net.Dialer.DialContext does.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Dial returns the first connection whose peer passes the check of the TLS configuration. Another device can have the
// address of the peer in a foreign network, so an address that only answers is not enough. Earlier addresses get a
// small lead. Without a dial function, it uses the network of this host.
func Dial(ctx context.Context, dial DialFunc, addresses []string, configuration *tls.Config) (*tls.Conn, error) {
	if len(addresses) == 0 {
		return nil, errors.New("no address is known")
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	type result struct {
		connection *tls.Conn
		err        error
	}
	results := make(chan result)
	next := time.NewTimer(0)
	defer next.Stop()
	var failure error
	for started, ended := 0, 0; ended < len(addresses); {
		select {
		case <-next.C:
			if started == len(addresses) {
				continue
			}
			address := addresses[started]
			started++
			next.Reset(dialLead)
			go func() {
				connection, err := handshake(ctx, dial, address, configuration)
				select {
				case results <- result{connection, err}:
				case <-ctx.Done():
					if err == nil {
						connection.Close()
					}
				}
			}()
		case got := <-results:
			if got.err == nil {
				return got.connection, nil
			}
			failure = errors.Join(failure, got.err)
			ended++
			next.Reset(0)
		case <-ctx.Done():
			return nil, errors.Join(failure, ctx.Err())
		}
	}
	return nil, failure
}

func handshake(ctx context.Context, dial DialFunc, address string, configuration *tls.Config) (*tls.Conn, error) {
	socket, err := dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	connection := tls.Client(socket, configuration)
	if err := connection.HandshakeContext(ctx); err != nil {
		socket.Close()
		return nil, fmt.Errorf("%s: %w", address, err)
	}
	return connection, nil
}
