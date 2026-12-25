package agent

import (
	"fmt"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/transport"
)

// Configuration is the content of agent.yaml.
type Configuration struct {
	Directory string `yaml:"directory"`
	// Runtime is the socket for managed containers, such as unix:///run/docker.sock.
	Runtime string `yaml:"runtime"`
	// Libvirt is the socket for VMs, such as /run/libvirt/libvirt-sock. It is empty on a host without VMs.
	Libvirt string `yaml:"libvirt,omitempty"`
	// LANAddress is the address for ports with `bind: lan`. The default is the address of the main route.
	LANAddress string `yaml:"lan_address,omitempty"`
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

// Address returns the LAN address of this host.
func (c Configuration) Address() (string, error) {
	if c.LANAddress != "" {
		return c.LANAddress, nil
	}
	return transport.LANAddress()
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
