package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

const (
	tailscaledSocket  = "/run/tailscale/tailscaled.sock"
	tailscaledTimeout = 3 * time.Second
)

// tailnetAddress returns the address of this host in its tailnet. The address is not valid on a host outside of one.
func tailnetAddress(ctx context.Context, socket string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, tailscaledTimeout)
	defer cancel()
	// tailscaled answers only under this name.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status?peers=false", nil)
	if err != nil {
		return netip.Addr{}, err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	response, err := client.Do(request)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return netip.Addr{}, nil
	}
	if err != nil {
		return netip.Addr{}, fmt.Errorf("ask tailscaled for its address: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("ask tailscaled for its address: %s", response.Status)
	}
	var status struct {
		BackendState string
		// TUN is false when this host has no network interface for the tailnet, so nothing can listen there.
		TUN          bool
		TailscaleIPs []netip.Addr
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 1<<20)).Decode(&status); err != nil {
		return netip.Addr{}, fmt.Errorf("read the answer of tailscaled: %w", err)
	}
	if status.BackendState != "Running" || !status.TUN || len(status.TailscaleIPs) == 0 {
		return netip.Addr{}, nil
	}
	return status.TailscaleIPs[0], nil
}
