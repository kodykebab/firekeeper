package agent

import (
	"fmt"
	"net"
	"os"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/transport"
)

const accessPort = "7444"

// Configuration is the content of agent.yaml.
type Configuration struct {
	Directory string `yaml:"directory"`
	// Runtime is the socket for managed containers, such as unix:///run/docker.sock.
	Runtime string `yaml:"runtime"`
	// Libvirt is the socket for VMs, such as /run/libvirt/libvirt-sock. It is empty on a host without VMs.
	Libvirt string `yaml:"libvirt,omitempty"`
	// Observe holds more sockets whose containers Firekeeper shows. It never changes them.
	Observe []string `yaml:"observe,omitempty"`
	// LANAddress is the address for ports with `bind: lan`. The default is the address of the main route.
	LANAddress string `yaml:"lan_address,omitempty"`
	// Listen holds the private addresses for `fk ssh` and `fk forward`. The default is port 7444 of the LAN address.
	Listen []string `yaml:"listen,omitempty"`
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

// ListenAddresses returns the addresses for tunnels.
func (c Configuration) ListenAddresses() ([]string, error) {
	if len(c.Listen) > 0 {
		return c.Listen, nil
	}
	address, err := c.Address()
	if err != nil {
		return nil, err
	}
	return []string{net.JoinHostPort(address, accessPort)}, nil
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
