package observe

import (
	"context"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Domains reads libvirt.
type Domains interface {
	// List returns every domain of the host.
	List(ctx context.Context) ([]Domain, error)
	// Counters returns the statistics of one running domain.
	Counters(ctx context.Context, uuid string) (DomainCounters, error)
}

// Domain is one libvirt domain, managed or not.
type Domain struct {
	UUID        string
	Name        string
	State       model.ObservedState
	RawState    string
	Description string
	Disks       []string
	Networks    []string
	MemoryBytes int64
	Autostart   bool
}

// DomainCounters are the statistics of a domain since its start. A negative value is not supported.
type DomainCounters struct {
	CPUSeconds                      float64
	MemoryBytes                     float64
	ReadBytes, WrittenBytes         float64
	ReceivedBytes, TransmittedBytes float64
}

const domainRuntime = "libvirt"

func (d Domain) describe() found {
	result := found{domainUUID: d.UUID, Discovered: model.Discovered{
		Key: model.DiscoveryKey(domainRuntime, d.UUID), Kind: model.DiscoveredVM, Runtime: domainRuntime, Name: d.Name,
		State: d.State, RawState: d.RawState, Mounts: d.Disks, Networks: d.Networks, MemoryLimitBytes: d.MemoryBytes,
	}}
	if d.Autostart {
		result.RestartPolicy = "autostart"
	}
	// The libvirt provider of Vagrant writes the path of its file into the description.
	if path, found := strings.CutPrefix(strings.TrimSpace(d.Description), "Source: "); found {
		if directory, isVagrant := strings.CutSuffix(path, "/Vagrantfile"); isVagrant {
			result.VagrantDirectory = directory
		}
	}
	return result
}
