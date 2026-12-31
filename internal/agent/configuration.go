package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/internal/wake"
)

const accessPort = "7444"

const imageAddress = "127.0.0.1:7445"

// volumeDirectory is not in the directory of the agent, so nobody deletes data together with the agent.
const volumeDirectory = "/var/lib/firekeeper-volumes"

// PublicListeners are the loopback addresses to which tailscaled sends the requests for each public port.
// firekeeper-agent-setup has the same list.
var PublicListeners = map[uint16]string{443: "127.0.0.1:7446", 8443: "127.0.0.1:7447", 10000: "127.0.0.1:7448"}

// Configuration is the content of agent.yaml.
type Configuration struct {
	Directory string `yaml:"directory"`
	// Runtime is the socket for managed containers, such as unix:///run/docker.sock.
	Runtime string `yaml:"runtime"`
	// Libvirt is the socket for VMs, such as /run/libvirt/libvirt-sock. It is empty on a host without VMs.
	Libvirt string `yaml:"libvirt,omitempty"`
	// Observe holds more sockets whose containers Firekeeper shows. It never changes them.
	Observe []string `yaml:"observe,omitempty"`
	// Images is the directory for the images of deployed apps. Set it on one node of the cluster.
	Images string `yaml:"images,omitempty"`
	// ImageAddress is the loopback address where the runtime of this host finds these images.
	ImageAddress string `yaml:"image_address,omitempty"`
	// LANAddress is the address for ports with `bind: lan`. The default is the address of the main route.
	LANAddress string `yaml:"lan_address,omitempty"`
	// Listen holds the private addresses for `fk ssh` and `fk forward`. The default is port 7444 of the LAN address and
	// of the addresses in the networks of Tailscale and NetBird.
	Listen []string `yaml:"listen,omitempty"`
	// Volumes is the directory for volumes that the agent creates. The user of the agent must own it.
	Volumes      string                           `yaml:"volumes,omitempty"`
	StorageClass string                           `yaml:"storage_class,omitempty"`
	Locations    map[string]model.StorageLocation `yaml:"locations,omitempty"`
	// Router is the private address for browsers, such as 192.168.1.20:80. Set it on one node of the cluster.
	Router string `yaml:"router,omitempty"`
}

// LoadConfiguration reads the file and rejects unknown keys.
func LoadConfiguration(path string) (Configuration, error) {
	file, err := os.Open(path)
	if err != nil {
		return Configuration{}, err
	}
	defer file.Close()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var configuration Configuration
	if err := decoder.Decode(&configuration); err != nil {
		return Configuration{}, fmt.Errorf("%s: %w", path, err)
	}
	if configuration.Directory == "" || configuration.Runtime == "" {
		return Configuration{}, fmt.Errorf("%s: directory and runtime are required", path)
	}
	if configuration.Volumes == "" {
		configuration.Volumes = volumeDirectory
	}
	if !filepath.IsAbs(configuration.Volumes) {
		return Configuration{}, fmt.Errorf("%s: volumes must be an absolute path", path)
	}
	if err := configuration.checkLocations(); err != nil {
		return Configuration{}, err
	}
	if configuration.ImageAddress == "" {
		configuration.ImageAddress = imageAddress
	}
	if address, err := netip.ParseAddrPort(configuration.ImageAddress); err != nil || !address.Addr().IsLoopback() {
		return Configuration{}, fmt.Errorf("%s: image_address must be a loopback address with a port", path)
	}
	if configuration.Router != "" {
		if _, err := netip.ParseAddrPort(configuration.Router); err != nil {
			return Configuration{}, fmt.Errorf("%s: router must be an address with a port, such as 192.168.1.20:80", path)
		}
	}
	return configuration, nil
}

// Sockets returns each socket to observe once. The first one is the runtime.
func (c Configuration) Sockets() []string {
	var sockets []string
	for _, socket := range append([]string{c.Runtime}, c.Observe...) {
		if !slices.Contains(sockets, socket) {
			sockets = append(sockets, socket)
		}
	}
	return sockets
}

// Address returns the LAN address of this host.
func (c Configuration) Address() (string, error) {
	if c.LANAddress != "" {
		return c.LANAddress, nil
	}
	return transport.LANAddress()
}

// NetworkCard returns the card with the LAN address of this host.
func (c Configuration) NetworkCard() (model.NetworkCard, error) {
	address, err := c.Address()
	if err != nil {
		return model.NetworkCard{}, err
	}
	return wake.Card(address)
}

// ListenAddresses returns the addresses for tunnels, in the LAN and in the networks of Tailscale and NetBird. An error
// about one of them does not remove the others.
func (c Configuration) ListenAddresses(ctx context.Context) ([]string, error) {
	if len(c.Listen) > 0 {
		return c.Listen, nil
	}
	var addresses []string
	inLAN, lanErr := c.Address()
	if lanErr == nil {
		addresses = append(addresses, net.JoinHostPort(inLAN, accessPort))
	}
	inTailnet, tailnetErr := tailnetAddress(ctx, tailscaledSocket)
	if inTailnet.IsValid() {
		addresses = append(addresses, net.JoinHostPort(inTailnet.String(), accessPort))
		lanErr = nil // a server with a public address has only the tailnet
	}
	if network := transport.NetBird(); network.IsValid() {
		addresses = append(addresses, net.JoinHostPort(network.Addr().String(), accessPort))
		lanErr = nil
	}
	return addresses, errors.Join(lanErr, tailnetErr)
}

// PublicAddresses returns the addresses in the internet that lead to the router of this host.
func (c Configuration) PublicAddresses(ctx context.Context) ([]string, error) {
	return funnelAddresses(ctx, tailscaledSocket, PublicListeners)
}

// ThisHost describes the machine. A value that cannot be read stays empty.
func ThisHost() Host {
	host := Host{OperatingSystem: goruntime.GOOS + "/" + goruntime.GOARCH}
	if content, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		host.BootID = strings.TrimSpace(string(content))
	}
	if content, err := os.ReadFile("/etc/os-release"); err == nil {
		for line := range strings.Lines(string(content)) {
			if name, found := strings.CutPrefix(strings.TrimSpace(line), "PRETTY_NAME="); found {
				host.OperatingSystem = strings.Trim(name, `"`) + " " + goruntime.GOARCH
			}
		}
	}
	if content, err := os.ReadFile("/proc/meminfo"); err == nil {
		for line := range strings.Lines(string(content)) {
			if fields := strings.Fields(line); len(fields) == 3 && fields[0] == "MemTotal:" {
				kibibytes, _ := strconv.ParseInt(fields[1], 10, 64)
				host.MemoryBytes = kibibytes << 10
			}
		}
	}
	return host
}
