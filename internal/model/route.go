package model

import (
	"regexp"
	"strings"
)

// Route gives a workload an address for the browser. The router sends the requests for the host to the port.
type Route struct {
	Host string `json:"host"`
	Port uint16 `json:"port"`
	// PublicPort opens the workload to the internet on this port of the router node. Zero keeps it private.
	PublicPort uint16 `json:"public_port,omitempty"`
	// PublicHost opens the workload to the internet with this name in the Cloudflare account of the user.
	PublicHost string `json:"public_host,omitempty"`
}

var hostPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Problem says why the route is not valid. It is empty for a valid one.
func (r Route) Problem() string {
	switch {
	case len(r.Host) > 253 || !hostPattern.MatchString(r.Host):
		return "route.host must be a name with a dot, in lowercase letters, such as notes.local"
	case r.IsLocal() && strings.Count(r.Host, ".") != 1:
		// Many Linux devices look up only such names with multicast DNS.
		return "route.host can have only one part before .local"
	case r.Port == 0:
		return "route.port is required"
	case r.PublicPort != 0 && r.PublicPort != 443 && r.PublicPort != 8443 && r.PublicPort != 10000:
		return "route.public_port must be 443, 8443 or 10000, because Tailscale Funnel has only these"
	case r.PublicHost != "" && r.PublicPort != 0:
		return "route can have public_host or public_port, not both"
	case r.PublicHost != "" && (len(r.PublicHost) > 253 || !hostPattern.MatchString(r.PublicHost) || strings.HasSuffix(r.PublicHost, ".local")):
		return "route.public_host must be a name in your domain, in lowercase letters, such as notes.example.com"
	}
	return ""
}

// IsLocal reports whether the router announces the name in the local network.
func (r Route) IsLocal() bool { return strings.HasSuffix(r.Host, ".local") }

// IsPublic reports whether the workload is open to the internet.
func (r Route) IsPublic() bool { return r.PublicPort != 0 || r.PublicHost != "" }

// PublicSocket is where cloudflared finds the router. The controller writes it into the settings of the tunnel.
const PublicSocket = "/run/firekeeper-agent/public.sock"

// Routing is what a node knows about the router of the cluster.
type Routing struct {
	// RouterKey belongs to the node with the router. It may connect to each workload that has a route.
	RouterKey []byte `json:"router_key,omitempty"`
	// Targets has the routes of all nodes. Only the router gets them.
	Targets []RouteTarget `json:"targets,omitempty"`
	// TunnelToken lets cloudflared on the router node open the Cloudflare Tunnel. Only the router gets it.
	TunnelToken string `json:"tunnel_token,omitempty"`
}

// RouteTarget says where the router finds a workload.
type RouteTarget struct {
	Host       string   `json:"host"`
	PublicPort uint16   `json:"public_port,omitempty"`
	PublicHost string   `json:"public_host,omitempty"`
	WorkloadID string   `json:"workload_id"`
	NodeKey    []byte   `json:"node_key"`
	Addresses  []string `json:"addresses"`
	// NetworkCard is set when the host can sleep. The router then wakes it.
	NetworkCard NetworkCard `json:"network_card,omitzero"`
}
