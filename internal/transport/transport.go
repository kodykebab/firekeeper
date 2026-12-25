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
	// MaximumMessage is the largest message that a side accepts.
	MaximumMessage = 1 << 20
)

// ErrPublicAddress means that a listener would be reachable from the internet.
var ErrPublicAddress = errors.New("firekeeper listens only on a private address")

// The shared address space of RFC 6598, which Tailscale uses.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// Listen opens a TCP listener on a private address.
func Listen(ctx context.Context, address string) (net.Listener, error) {
	parsed, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, fmt.Errorf("the listen address needs an IP address and a port: %w", err)
	}
	if !Private(parsed.Addr()) {
		return nil, fmt.Errorf("%w: %s", ErrPublicAddress, address)
	}
	var configuration net.ListenConfig
	return configuration.Listen(ctx, "tcp", address)
}

// Private reports whether an address belongs to this host, a LAN or a tailnet.
func Private(address netip.Addr) bool {
	address = address.Unmap()
	return address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || sharedAddresses.Contains(address)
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
		HTTP2: &http.HTTP2Config{SendPingTimeout: PingInterval, PingTimeout: pingTimeout},
	}
	server.Protocols.SetHTTP2(true)
	return server
}

// NewClient returns an HTTP/2 client with mutual TLS. It ignores the host in a URL and connects
// to the first address that answers.
func NewClient(configuration *tls.Config, addresses []string) *http.Client {
	transport := &http.Transport{
		TLSClientConfig: configuration, TLSHandshakeTimeout: dialTimeout, Protocols: new(http.Protocols),
		IdleConnTimeout: 2 * time.Minute,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return Dial(ctx, addresses)
		},
		HTTP2: &http.HTTP2Config{SendPingTimeout: PingInterval, PingTimeout: pingTimeout},
	}
	transport.Protocols.SetHTTP2(true)
	return &http.Client{Transport: transport}
}

// Dial connects to the first address that answers.
func Dial(ctx context.Context, addresses []string) (net.Conn, error) {
	failure := errors.New("no address is known")
	for index, address := range addresses {
		connection, err := (&net.Dialer{Timeout: dialTimeout / time.Duration(len(addresses))}).DialContext(ctx, "tcp", address)
		if err == nil {
			return connection, nil
		}
		if index == 0 {
			failure = nil
		}
		failure = errors.Join(failure, err)
	}
	return nil, failure
}
