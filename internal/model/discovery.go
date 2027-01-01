package model

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Discovered is an existing workload that Firekeeper found and does not manage. It holds no
// environment value, no command and no label, because these often contain passwords.
type Discovered struct {
	// Key identifies the workload on its node. A container that another tool creates again keeps it.
	Key              string        `json:"key"`
	Kind             string        `json:"kind"` // DiscoveredContainer or DiscoveredVM
	Runtime          string        `json:"runtime"`
	Name             string        `json:"name"`
	State            ObservedState `json:"state"`
	RawState         string        `json:"raw_state"`
	StartedAt        time.Time     `json:"started_at,omitzero"`
	Image            string        `json:"image,omitempty"`
	ComposeProject   string        `json:"compose_project,omitempty"`
	ComposeService   string        `json:"compose_service,omitempty"`
	DependsOn        []string      `json:"depends_on,omitempty"`
	VagrantDirectory string        `json:"vagrant_directory,omitempty"`
	Ports            []string      `json:"ports,omitempty"`
	Mounts           []string      `json:"mounts,omitempty"` // for a VM, its disks
	Networks         []string      `json:"networks,omitempty"`
	RestartPolicy    string        `json:"restart_policy,omitempty"`
	// RuntimeID is the ID of a container in its runtime.
	RuntimeID string `json:"runtime_id,omitempty"`
	// TakeoverProblem is why Firekeeper cannot manage a container as it is.
	TakeoverProblem  string   `json:"takeover_problem,omitempty"`
	EnvironmentNames []string `json:"environment_names,omitempty"`
	MemoryLimitBytes int64    `json:"memory_limit_bytes,omitempty"`
}

// Kinds of discovered workloads.
const (
	DiscoveredContainer = "CONTAINER"
	DiscoveredVM        = "VM"
)

// DiscoveryKey returns the key of a workload with this name in this runtime.
func DiscoveryKey(runtime, name string) string {
	hash := sha256.Sum256([]byte(runtime + "\x00" + name))
	return hex.EncodeToString(hash[:8])
}
