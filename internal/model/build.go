package model

import "time"

const (
	defaultBuildTime   = 30 * time.Minute
	minimumBuildMemory = 512 << 20
)

// BuildLimits bound one build on a node. Zero selects the default.
type BuildLimits struct {
	Time        time.Duration `json:"time,omitempty"`
	MemoryBytes int64         `json:"memory_bytes,omitempty"`
}

// OrDefault fills the limits that nobody set, for a host with this memory.
func (l BuildLimits) OrDefault(hostMemoryBytes int64) BuildLimits {
	if l.Time == 0 {
		l.Time = defaultBuildTime
	}
	if l.MemoryBytes == 0 {
		l.MemoryBytes = max(minimumBuildMemory, hostMemoryBytes/2)
	}
	return l
}
