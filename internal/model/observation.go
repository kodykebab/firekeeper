package model

import "time"

// ObservedState is what a runtime reports about a workload.
type ObservedState string

const (
	ObservedUnknown  ObservedState = "UNKNOWN"
	ObservedMissing  ObservedState = "MISSING"
	ObservedCreated  ObservedState = "CREATED"
	ObservedStopped  ObservedState = "STOPPED"
	ObservedRunning  ObservedState = "RUNNING"
	ObservedPaused   ObservedState = "PAUSED"
	ObservedStopping ObservedState = "STOPPING"
	ObservedCrashed  ObservedState = "CRASHED"
	ObservedOther    ObservedState = "OTHER"
)

// Age returns the age of an observation. It also counts the time that the host slept: the
// monotonic clock stops during sleep, and the wall clock can jump back.
func Age(at time.Time) time.Duration {
	return max(time.Since(at), time.Now().Round(0).Sub(at.Round(0)))
}

// Health is the result of the health checks of a workload.
type Health string

const (
	HealthUnknown   Health = "" // no check, or no result yet
	HealthHealthy   Health = "HEALTHY"
	HealthUnhealthy Health = "UNHEALTHY"
)

// Instance is one container or one VM that the runtime reports for a workload.
type Instance struct {
	RuntimeID  string        `json:"runtime_id"`
	WorkloadID string        `json:"workload_id"`
	Authority  string        `json:"authority,omitempty"`
	Generation uint64        `json:"generation"` // zero for a VM
	State      ObservedState `json:"state"`
	RawState   string        `json:"raw_state"`
	Reason     string        `json:"reason,omitempty"`
	ExitCode   int           `json:"exit_code,omitempty"`
	ProcessID  int           `json:"process_id,omitempty"`
	StartedAt  time.Time     `json:"started_at,omitzero"`
	// FinishedAt belongs to the last run of a container.
	FinishedAt  time.Time `json:"finished_at,omitzero"`
	ImageDigest string    `json:"image_digest,omitempty"`
	// MemoryBytes is the maximum memory of a VM or of an existing container. The intent holds the limit of any other one.
	MemoryBytes int64 `json:"memory_bytes,omitempty"`
	// ImageVolumes are the paths that the image keeps in volumes of its own, because no mount of the
	// manifest covers them. A new container does not get this data.
	ImageVolumes []string `json:"image_volumes,omitempty"`
	// Definition names the settings of a VM that Firekeeper created. It is empty for any other VM.
	Definition string `json:"definition,omitempty"`
	// Health is the result of the check that belongs to the image.
	Health Health `json:"health,omitempty"`
	// RestartPolicy, HostNetwork and Problem describe an existing container. Problem is why Firekeeper must not manage it.
	RestartPolicy string `json:"restart_policy,omitempty"`
	HostNetwork   bool   `json:"host_network,omitempty"`
	Problem       string `json:"problem,omitempty"`
	// Secrets holds the versions that the container got when it was created.
	Secrets map[string]uint64 `json:"secrets,omitempty"`
}

// Reason explains why the agent waits or why a person must act.
type Reason string

const (
	ReasonNone               Reason = ""
	ReasonMaintenance        Reason = "MAINTENANCE"
	ReasonRecoveryHold       Reason = "RECOVERY_HOLD"
	ReasonHostSleeping       Reason = "HOST_SLEEPING"
	ReasonHostStopping       Reason = "HOST_STOPPING"
	ReasonNotObserved        Reason = "NOT_OBSERVED"
	ReasonDependency         Reason = "DEPENDENCY"
	ReasonVolumeNotReady     Reason = "VOLUME_NOT_READY"
	ReasonRetryLater         Reason = "RETRY_LATER"
	ReasonImageUnavailable   Reason = "IMAGE_UNAVAILABLE"
	ReasonStopping           Reason = "STOPPING"
	ReasonSwitching          Reason = "SWITCHING"
	ReasonVersionFailed      Reason = "VERSION_FAILED"
	ReasonNotDeployed        Reason = "NOT_DEPLOYED"
	ReasonPaused             Reason = "PAUSED"
	ReasonDuplicate          Reason = "DUPLICATE"
	ReasonNewerGeneration    Reason = "NEWER_GENERATION"
	ReasonStopTimeout        Reason = "STOP_TIMEOUT"
	ReasonCrashLoop          Reason = "CRASH_LOOP"
	ReasonActionFailed       Reason = "ACTION_FAILED"
	ReasonOperationUnknown   Reason = "OPERATION_UNKNOWN"
	ReasonDomainMissing      Reason = "DOMAIN_MISSING"
	ReasonDomainUnsafe       Reason = "DOMAIN_UNSAFE"
	ReasonDomainCrashed      Reason = "DOMAIN_CRASHED"
	ReasonContainerMissing   Reason = "CONTAINER_MISSING"
	ReasonContainerUnsafe    Reason = "CONTAINER_UNSAFE"
	ReasonReplacedRuns       Reason = "REPLACED_RUNS"
	ReasonUnexpectedState    Reason = "UNEXPECTED_STATE"
	ReasonRuntimeUnavailable Reason = "RUNTIME_UNAVAILABLE"
	ReasonStateUnwritable    Reason = "STATE_UNWRITABLE"
	ReasonBackup             Reason = "BACKUP"
	ReasonRestore            Reason = "RESTORE"
)
