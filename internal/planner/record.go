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

// Preparation survives a lost start reply. Only the pass that first saves it can start the command.
type Preparation struct {
	ID       string    `json:"id"`
	Deadline time.Time `json:"deadline"`
	// Exit is saved before deleting the container. Done means cleanup finished.
	Exit string `json:"exit,omitempty"`
	Done bool   `json:"done,omitempty"`
}

// Record is what the agent remembers about its work on one generation of the container.
type Record struct {
	Starts      []time.Time `json:"starts,omitempty"`
	Attempts    int         `json:"attempts,omitempty"`
	NextAttempt time.Time   `json:"next_attempt,omitzero"`
	LastError   string      `json:"last_error,omitempty"`
	// Outages counts the downloads that failed because of the network or the registry. They use no attempt.
	Outages int `json:"outages,omitempty"`
	// CrashLoop stays set until a new generation or a long healthy run.
	CrashLoop bool `json:"crash_loop,omitempty"`
	// StopSentTo and StopSentAt describe the first request of the current stop. Its deadline counts from there.
	StopSentTo     string    `json:"stop_sent_to,omitempty"`
	StopSentAt     time.Time `json:"stop_sent_at,omitzero"`
	StopRepeatedAt time.Time `json:"stop_repeated_at,omitzero"`
	// HealthyID and HealthyStart name the last run that was healthy at least once.
	HealthyID        string    `json:"healthy_id,omitempty"`
	HealthyStart     time.Time `json:"healthy_start,omitzero"`
	CompletedRestart uint64    `json:"completed_restart,omitempty"`
	// FrozenID names the container that the agent froze. Another tool paused any other one.
	FrozenID string    `json:"frozen_id,omitempty"`
	FrozenAt time.Time `json:"frozen_at,omitzero"`
	// FrozenForBackup means that the container was awake, so it thaws after the backup.
	FrozenForBackup bool `json:"frozen_for_backup,omitempty"`
	// RestingID names the container that the agent stops, or stopped, because nobody uses it.
	RestingID string `json:"resting_id,omitempty"`
	// Rejection is set when the container of this generation failed next to an older one.
	Rejection   *Rejection   `json:"rejection,omitempty"`
	Operation   *Operation   `json:"operation,omitempty"`
	Preparation *Preparation `json:"preparation,omitempty"`
	Task        TaskRecord   `json:"task,omitzero"`
}

// Rejection names the older container that stays, and why the new one failed.
type Rejection struct {
	KeptID string `json:"kept_id"`
	Detail string `json:"detail"`
}

// ForNewGeneration returns the record with new limits. An unresolved operation stays.
func (r Record) ForNewGeneration() Record {
	return Record{CompletedRestart: r.CompletedRestart, FrozenID: r.FrozenID, FrozenForBackup: r.FrozenForBackup, Operation: r.Operation, Task: r.Task, Preparation: r.Preparation}
}

// Reject notes that the new container failed and that the target of the decision stays.
func (r Record) Reject(decision Decision) Record {
	r.Rejection = &Rejection{KeptID: decision.Target, Detail: decision.Detail}
	return r
}

// Serves reports whether the instance is the one that should run now.
func (r Record) Serves(instance model.Instance, generation uint64) bool {
	if r.Rejection != nil {
		return instance.RuntimeID == r.Rejection.KeptID
	}
	return instance.Generation == generation
}

func (r Record) froze(instance model.Instance) bool {
	return instance.State == model.ObservedPaused && instance.RuntimeID == r.FrozenID
}

func (r Record) rests(instance model.Instance) bool {
	return instance.State == model.ObservedStopped && instance.RuntimeID == r.RestingID
}

// SeenAwake forgets a sleep that ended. A later pause of the same container has another cause.
func (r Record) SeenAwake(instances []model.Instance) Record {
	for _, instance := range instances {
		if instance.State != model.ObservedRunning {
			continue
		}
		// An open thaw has worked, also when its reply is lost.
		if instance.RuntimeID == r.FrozenID && (r.Operation == nil || r.Operation.Action == ActionThaw) {
			r.FrozenID, r.FrozenForBackup = "", false
		}
		if r.Operation == nil && instance.RuntimeID == r.RestingID && r.StopSentTo == r.RestingID && !r.StopSent(instance) {
			r.RestingID = "" // another tool started it
		}
	}
	return r
}

// SeenUse keeps a container that was about to stop, unless the stop request is already out.
func (r Record) SeenUse(instances []model.Instance) Record {
	for _, instance := range instances {
		if r.Operation == nil && instance.State == model.ObservedRunning && instance.RuntimeID == r.RestingID && !r.StopSent(instance) {
			r.RestingID = ""
		}
	}
	return r
}

// StopSent reports whether this run of the instance got a stop request.
func (r Record) StopSent(instance model.Instance) bool {
	return r.StopSentTo == instance.RuntimeID && !instance.StartedAt.After(r.StopSentAt)
}

// Begin notes an operation before the runtime call.
func (r Record) Begin(id string, decision Decision, now time.Time) Record {
	r.Operation = &Operation{ID: id, Action: decision.Action, Target: decision.Target}
	switch decision.Action {
	case ActionStart:
		r.Starts = append(recentStarts(r.Starts, now), now)
		if !r.Task.WantedAt.IsZero() {
			r.Task.RunID = decision.Target
		}
	case ActionFreeze:
		r.FrozenID, r.FrozenAt, r.FrozenForBackup, r.RestingID = decision.Target, now, decision.ForBackup, ""
	case ActionThaw:
		r.RestingID = ""
		if decision.Rest {
			// The container ran until nobody needed it, so its next start is no sign of a crash.
			r.RestingID, r.Starts = decision.Target, nil
		}
	case ActionStop, ActionKill:
		if decision.Repeat {
			r.StopRepeatedAt = now
		} else {
			r.StopSentTo, r.StopSentAt, r.StopRepeatedAt = decision.Target, now, time.Time{}
		}
	}
	return r
}

func (r Record) nextShutdown() time.Time {
	if r.StopRepeatedAt.After(r.StopSentAt) {
		return r.StopRepeatedAt.Add(ShutdownInterval)
	}
	return r.StopSentAt.Add(ShutdownInterval)
}

func (r *Record) forgetStop() {
	r.StopSentTo, r.StopSentAt, r.StopRepeatedAt = "", time.Time{}, time.Time{}
}

// Succeed notes that the runtime confirmed the operation.
func (r Record) Succeed(intent model.Intent) Record {
	if r.Operation != nil && r.Operation.Action == ActionStart {
		r.forgetStop()
		r.CompletedRestart, r.RestingID = intent.Restart, ""
	}
	if r.Operation != nil && r.Operation.Action == ActionThaw {
		r.FrozenID, r.FrozenForBackup = "", false
	}
	r.Operation = nil
	return r
}

// Fail notes a failed attempt. A resolved failure also ends the operation.
func (r Record) Fail(message string, resolved bool, now time.Time) Record {
	if resolved && r.Operation != nil {
		// After a refused repeat, the first request still counts.
		if r.Operation.Target == r.StopSentTo && r.StopRepeatedAt.IsZero() {
			r.forgetStop()
		}
		if r.Operation.Action == ActionStart && len(r.Starts) > 0 {
			// The workload did not run, so this is no crash.
			r.Starts = slices.Clone(r.Starts[:len(r.Starts)-1])
			r.Task.RunID = ""
		}
		if r.Operation.Action == ActionFreeze {
			r.FrozenID, r.FrozenForBackup = "", false // another tool was faster
		}
		r.Operation = nil
	}
	r.Attempts++
	return r.pause(message, r.Attempts, MaximumDelay, now)
}

// FailDownload notes that the image is not available now.
func (r Record) FailDownload(message string, now time.Time) Record {
	r.Outages++
	return r.pause(message, r.Outages, maximumDownloadDelay, now)
}

func (r Record) pause(message string, failures int, maximum time.Duration, now time.Time) Record {
	r.LastError = message
	delay := min(time.Second<<min(failures, 10), maximum)
	r.NextAttempt = now.Add(delay/2 + rand.N(delay/2))
	return r
}

// hasFailures reports whether earlier failures still limit the next actions.
func (r Record) hasFailures() bool { return r.Attempts > 0 || r.Outages > 0 || r.CrashLoop }

// Clear ends an operation after the agent observed the workload again.
func (r Record) Clear(reached bool, intent model.Intent) Record {
	if reached {
		return r.Succeed(intent)
	}
	if r.Operation != nil && r.Operation.Target == r.StopSentTo {
		r.forgetStop()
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
	r.Starts, r.Attempts, r.Outages, r.NextAttempt, r.LastError, r.CrashLoop = nil, 0, 0, time.Time{}, "", false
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
