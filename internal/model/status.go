package model

import "time"

// WorkloadStatus is what the agent reports about one workload.
type WorkloadStatus struct {
	WorkloadID string `json:"workload_id"`
	// AcceptedGeneration is the generation that the agent saved.
	AcceptedGeneration uint64 `json:"accepted_generation"`
	// ObservedGeneration is the generation that the agent compared with a fresh observation.
	ObservedGeneration uint64        `json:"observed_generation"`
	Converged          bool          `json:"converged"`
	State              ObservedState `json:"state"`
	Instance           Instance      `json:"instance"`
	Health             Health        `json:"health,omitempty"`
	// Action is the step that the agent takes or waits for.
	Action            string    `json:"action"`
	Blocked           bool      `json:"blocked"`
	Reason            Reason    `json:"reason,omitempty"`
	Detail            string    `json:"detail,omitempty"`
	Operation         string    `json:"operation,omitempty"`
	SampledAt         time.Time `json:"sampled_at"`
	PreparationID     string    `json:"preparation_id,omitempty"`
	PreparationResult string    `json:"preparation_result,omitempty"`
	// Task is nil for a workload that runs all the time.
	Task *TaskStatus `json:"task,omitempty"`
	// Calls has one entry for each call of the intent.
	Calls []CallStatus `json:"calls,omitempty"`
	// FailedID is the container of a new version that failed while the old one stays. Only the agent uses it.
	FailedID string `json:"-"`
	// Stopping means that the running instance got a stop request, so a new connection must wait. Only the agent uses it.
	Stopping bool `json:"-"`
	// LeaseID names the last request to keep the workload awake. AwakeUntil is zero without a lease.
	LeaseID    string    `json:"lease_id,omitempty"`
	AwakeUntil time.Time `json:"awake_until,omitzero"`
}
