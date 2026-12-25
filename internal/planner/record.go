package planner

import (
	"math/rand/v2"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Operation is a runtime call whose result is not known yet. The agent saves it before the call.
type Operation struct {
	ID     string `json:"id"`
	Action Action `json:"action"`
	Target string `json:"target,omitempty"`
}

// Record is what the agent remembers about its work on one generation.
type Record struct {
	Starts      []time.Time `json:"starts,omitempty"`
	Attempts    int         `json:"attempts,omitempty"`
	NextAttempt time.Time   `json:"next_attempt,omitzero"`
	LastError   string      `json:"last_error,omitempty"`
	// CrashLoop stays set until a new generation or a long healthy run.
	CrashLoop bool `json:"crash_loop,omitempty"`
	// StopSentTo and StopSentAt describe the last stop signal.
	StopSentTo string    `json:"stop_sent_to,omitempty"`
	StopSentAt time.Time `json:"stop_sent_at,omitzero"`
	// HealthyID and HealthyStart name the last run that was healthy at least once.
	HealthyID        string     `json:"healthy_id,omitempty"`
	HealthyStart     time.Time  `json:"healthy_start,omitzero"`
	CompletedRestart uint64     `json:"completed_restart,omitempty"`
	Operation        *Operation `json:"operation,omitempty"`
}

// ForNewGeneration returns the record with new limits. An unresolved operation stays.
func (r Record) ForNewGeneration() Record {
	return Record{CompletedRestart: r.CompletedRestart, Operation: r.Operation}
}

// Begin notes an operation before the runtime call.
func (r Record) Begin(id string, decision Decision, now time.Time) Record {
	r.Operation = &Operation{ID: id, Action: decision.Action, Target: decision.Target}
	switch decision.Action {
	case ActionStart:
		r.Starts = append(recentStarts(r.Starts, now), now)
	case ActionStop, ActionKill:
		r.StopSentTo, r.StopSentAt = decision.Target, now
	}
	return r
}

// Succeed notes that the runtime confirmed the operation.
func (r Record) Succeed(intent model.Intent) Record {
	if r.Operation != nil && r.Operation.Action == ActionStart {
		r.StopSentTo, r.StopSentAt = "", time.Time{}
		r.CompletedRestart = intent.Restart
	}
	r.Operation = nil
	return r
}

// Fail notes a failed attempt. A resolved failure also ends the operation.
func (r Record) Fail(message string, resolved bool, now time.Time) Record {
	if resolved && r.Operation != nil {
		if r.Operation.Target == r.StopSentTo {
			r.StopSentTo, r.StopSentAt = "", time.Time{}
		}
		if r.Operation.Action == ActionStart && len(r.Starts) > 0 {
			// The workload did not run, so this is no crash.
			r.Starts = slices.Clone(r.Starts[:len(r.Starts)-1])
		}
		r.Operation = nil
	}
	r.Attempts++
	r.LastError = message
	delay := min(time.Second<<min(r.Attempts, 10), MaximumDelay)
	r.NextAttempt = now.Add(delay/2 + rand.N(delay/2))
	return r
}

// Clear ends an operation after the agent observed the workload again.
func (r Record) Clear(reached bool, intent model.Intent) Record {
	if reached {
		return r.Succeed(intent)
	}
	if r.Operation != nil && r.Operation.Target == r.StopSentTo {
		r.StopSentTo, r.StopSentAt = "", time.Time{}
	}
	r.Operation = nil
	return r
}

// SeenHealthy notes the run of the current instance as healthy.
func (r Record) SeenHealthy(health model.Health, instances []model.Instance, generation uint64) Record {
	if health != model.HealthHealthy {
		return r
	}
	for _, instance := range instances {
		if instance.State == model.ObservedRunning && instance.Generation == generation {
			r.HealthyID, r.HealthyStart = instance.RuntimeID, instance.StartedAt
		}
	}
	return r
}

// ResetCounters clears the limits after a long healthy run.
func (r Record) ResetCounters() Record {
	r.Starts, r.Attempts, r.NextAttempt, r.LastError, r.CrashLoop = nil, 0, time.Time{}, "", false
	return r
}

func recentStarts(starts []time.Time, now time.Time) []time.Time {
	var recent []time.Time
	for _, start := range starts {
		if now.Sub(start) < CrashWindow {
			recent = append(recent, start)
		}
	}
	return recent
}
