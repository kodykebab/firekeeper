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
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	tailscaledSocket  = "/run/tailscale/tailscaled.sock"
	tailscaledTimeout = 3 * time.Second
)

// tailnetAddress returns the address of this host in its tailnet. The address is not valid on a host outside of one.
func tailnetAddress(ctx context.Context, socket string) (netip.Addr, error) {
	var status struct {
		BackendState string
		// TUN is false when this host has no network interface for the tailnet, so nothing can listen there.
		TUN          bool
		TailscaleIPs []netip.Addr
	}
	if err := askTailscaled(ctx, socket, "status?peers=false", &status); err != nil {
		return netip.Addr{}, err
	}
	if status.BackendState != "Running" || !status.TUN || len(status.TailscaleIPs) == 0 {
		return netip.Addr{}, nil
	}
	return status.TailscaleIPs[0], nil
}

// funnelAddresses returns the addresses in the internet that lead to one of the listeners of the router.
func funnelAddresses(ctx context.Context, socket string, listeners map[uint16]string) ([]string, error) {
	var configuration struct {
		AllowFunnel map[string]bool
		Web         map[string]struct {
			Handlers map[string]struct{ Proxy string }
		}
	}
	if err := askTailscaled(ctx, socket, "serve-config", &configuration); err != nil {
		return nil, err
	}
	var addresses []string
	for port, listener := range listeners {
		for address, allowed := range configuration.AllowFunnel {
			if allowed && strings.HasSuffix(address, ":"+strconv.Itoa(int(port))) && configuration.Web[address].Handlers["/"].Proxy == "http://"+listener {
				addresses = append(addresses, address)
			}
		}
	}
	slices.Sort(addresses)
	return addresses, nil
}

// askTailscaled leaves the answer empty on a host without a running tailscaled.
func askTailscaled(ctx context.Context, socket, path string, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, tailscaledTimeout)
	defer cancel()
	// tailscaled answers only under this name.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/"+path, nil)
	if err != nil {
		return err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	response, err := client.Do(request)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ask tailscaled: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("ask tailscaled: %s", response.Status)
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 1<<20)).Decode(answer); err != nil {
		return fmt.Errorf("read the answer of tailscaled: %w", err)
	}
	return nil
}
