package engine

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

// pass observes every workload once and starts the next steps. It returns the time until the
// next pass that nothing else triggers.
func (e *Engine) pass(ctx context.Context) time.Duration {
	workloads, err := e.store.Workloads(ctx)
	if err != nil {
		e.fail(ctx, "read the saved intent", err)
		return sweepInterval
	}
	holds, err := e.store.Holds(ctx)
	if err != nil {
		e.fail(ctx, "read the holds", err)
		return sweepInterval
	}
	observation := e.observe(ctx, workloads)
	inputs := e.inputs(ctx, workloads, holds, observation)

	next := sweepInterval
	statuses := make(map[string]model.WorkloadStatus, len(workloads))
	for index, workload := range workloads {
		id := workload.Intent.WorkloadID
		if workload.Finished {
			statuses[id] = finishedStatus(workload.Intent, observation.at)
			continue
		}
		decision := planner.Decide(inputs[index])
		if action, busy := e.busy[id]; busy {
			decision = planner.Decision{Action: action}
		} else if e.outdated(observation) {
			e.Wake()
		} else if err := e.saveSeen(ctx, &workload, inputs[index].Record); err != nil {
			e.fail(ctx, "save what a workload did", err)
			return sweepInterval
		} else if preparing, err := e.prepare(ctx, &workload, inputs[index], observation); err != nil {
			e.fail(ctx, "save the pre-deploy command", err)
			return sweepInterval
		} else if preparing {
			decision = planner.Decision{Action: planner.ActionWait, Detail: "running the pre-deploy command"}
		} else if err := e.act(ctx, workload, inputs[index], decision); err != nil {
			e.fail(ctx, "save the state of a workload", err)
			return sweepInterval
		}
		result := status(inputs[index], decision, observation.at)
		if result.LeaseID = workload.LeaseID; workload.AwakeUntil.After(observation.at) {
			result.AwakeUntil = workload.AwakeUntil
		}
		if command := workload.Record.Preparation; command != nil {
			result.PreparationID = command.ID
			if command.Done {
				result.PreparationResult = command.Exit
			} else {
				result.Operation = command.ID
				next = min(next, time.Second)
			}
		}
		statuses[id] = result
		next = min(next, untilNext(inputs[index], decision))
	}
	e.publish(statuses, observation.problem)
	return next
}

// saveSeen saves the first healthy result of a run, which allows a later restart, the end of a sleep, and the
// progress of a task.
func (e *Engine) saveSeen(ctx context.Context, workload *store.Workload, record planner.Record) error {
	if workload.Record.HealthyID == record.HealthyID && workload.Record.HealthyStart.Equal(record.HealthyStart) && workload.Record.FrozenID == record.FrozenID && workload.Record.RestingID == record.RestingID && workload.Record.Task == record.Task {
		return nil
	}
	workload.Record = record
	return e.store.SaveRecord(ctx, workload.Intent, record)
}

// observation is the answer of each runtime. A map is nil when its runtime did not answer.
type observation struct {
	at         time.Time
	problem    model.Reason
	paused     model.Reason
	pauses     int
	containers map[string][]model.Instance
	// replaced holds the IDs of the containers that run although a workload took their place.
	replaced map[string]bool
	domains  map[string]domain
}

func (e *Engine) observe(ctx context.Context, workloads []store.Workload) observation {
	result := observation{at: time.Now()}
	result.paused, result.pauses = e.pause()
	var err error
	if result.domains, err = e.observeVMs(ctx, workloads); err != nil {
		e.log.Warn("libvirt did not answer", "error", err)
		result.problem = model.ReasonRuntimeUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	existing, replaced, ids := map[string]model.Intent{}, map[string]bool{}, []string{}
	for _, workload := range workloads {
		if workload.Intent.TakesOver() && !workload.Finished {
			id := workload.Intent.Container.Existing.ID
			existing[id], ids = workload.Intent, append(ids, id)
		}
		if id := workload.Intent.Replaces; id != "" && !workload.Finished {
			replaced[id], ids = true, append(ids, id)
		}
	}
	instances, err := e.containers.List(ctx, ids)
	if err != nil {
		e.log.Warn("the runtime did not answer", "error", err)
		result.problem = model.ReasonRuntimeUnavailable
		return result
	}
	result.containers, result.replaced = map[string][]model.Instance{}, map[string]bool{}
	for _, instance := range instances {
		if replaced[instance.RuntimeID] {
			result.replaced[instance.RuntimeID] = planner.Active(instance)
			continue
		}
		if intent, found := existing[instance.RuntimeID]; found {
			instance.WorkloadID, instance.Authority, instance.Generation = intent.WorkloadID, e.authority, intent.InstanceGeneration()
		}
		if instance.Authority == e.authority {
			result.containers[instance.WorkloadID] = append(result.containers[instance.WorkloadID], instance)
		}
	}
	return result
}

func (e *Engine) inputs(ctx context.Context, workloads []store.Workload, holds map[model.Reason]string, seen observation) []planner.Input {
	peers := map[string]map[string]planner.Peer{}
	thawed := map[string]bool{}
	inputs := make([]planner.Input, len(workloads))
	for index, workload := range workloads {
		intent := workload.Intent
		input := planner.Input{
			Now: seen.at, Intent: intent, Record: workload.Record, Fresh: seen.containers != nil,
			Instances: seen.containers[intent.WorkloadID], ReplacedRuns: seen.replaced[intent.Replaces], ImageReady: workload.Digest != "" && !workload.ImageMissing,
		}
		if intent.IsVM() {
			domain := seen.domains[intent.WorkloadID]
			input.Fresh, input.Instances, input.DomainProblem = seen.domains != nil, domain.instances, domain.problem
		}
		for _, reason := range []model.Reason{model.ReasonRecoveryHold, model.ReasonMaintenance} {
			if _, held := holds[reason]; held {
				input.Hold = reason
			}
		}
		if seen.paused != model.ReasonNone {
			input.Hold = seen.paused
		}
		input.StoppingSince = e.trackStopping(input)
		if input.Fresh {
			input.Health = e.health(ctx, input)
			input.Record = input.Record.SeenHealthy(input.Health, input.Instances, intent.InstanceGeneration()).SeenAwake(input.Instances).SeenTask(intent, input.Instances, seen.at)
		}
		e.applyStill(&input)
		input.InUse = e.used(intent.WorkloadID) || workload.AwakeUntil.After(seen.at)
		thawed[intent.WorkloadID] = workload.Record.FrozenID != "" && input.Record.FrozenID == ""
		inputs[index] = input
		if peers[intent.Stack] == nil {
			peers[intent.Stack] = map[string]planner.Peer{}
		}
		peers[intent.Stack][intent.Name] = peer(input)
	}
	for index := range inputs {
		intent := inputs[index].Intent
		inputs[index].DependencyProblem = planner.DependencyProblem(intent, peers[intent.Stack])
		inputs[index].DependentsRunning = planner.DependentsRunning(intent.Name, peers[intent.Stack])
		inputs[index].DependencyAsleep = planner.DependencyAsleep(intent, peers[intent.Stack])
		inputs[index].DependentUp = planner.DependentUp(intent.Name, peers[intent.Stack])
		e.trackSleep(inputs[index], inputs[index].InUse || planner.Awaited(intent.Name, peers[intent.Stack]), peers[intent.Stack][intent.Name].Running)
		inputs[index].InUse = inputs[index].InUse || planner.Needed(intent.Name, peers[intent.Stack])
		if inputs[index].InUse {
			inputs[index].Record = inputs[index].Record.SeenUse(inputs[index].Instances)
		}
		inputs[index].LastUse = e.noteUse(intent.WorkloadID, inputs[index].InUse || thawed[intent.WorkloadID], seen.at)
		if intent.Desired == model.DesiredRunning {
			inputs[index].VolumeProblem = e.volumeProblem(intent.Volumes)
		}
	}
	return inputs
}

func (e *Engine) volumeProblem(volumes []model.Volume) string {
	for _, volume := range volumes {
		if problem := e.checkVolume(volume); problem != "" {
			return volume.Name + ": " + problem
		}
	}
	return ""
}

func (e *Engine) trackStopping(input planner.Input) time.Time {
	id := input.Intent.WorkloadID
	for _, instance := range input.Instances {
		if instance.State != model.ObservedStopping {
			continue
		}
		if e.stoppingSince[id].IsZero() {
			e.stoppingSince[id] = input.Now
		}
		return e.stoppingSince[id]
	}
	if input.Fresh {
		delete(e.stoppingSince, id)
	}
	return e.stoppingSince[id]
}

func peer(input planner.Input) planner.Peer {
	result := planner.Peer{Intent: input.Intent, Health: input.Health, Stopped: input.Fresh, Asleep: input.Asleep() || input.RestsAsTask(), InUse: input.InUse, RestDue: input.RestDue()}
	for _, instance := range input.Instances {
		switch instance.State {
		case model.ObservedRunning:
			result.Running, result.Stopped = input.Fresh, false
			result.Current = result.Current || input.Intent.IsVM() || input.Record.Serves(instance, input.Intent.InstanceGeneration())
		case model.ObservedCreated, model.ObservedStopped, model.ObservedCrashed:
		default:
			result.Stopped = false
		}
	}
	return result
}

// untilNext returns when time alone can change the decision.
func untilNext(input planner.Input, decision planner.Decision) time.Duration {
	var at time.Time
	switch decision.Reason {
	case model.ReasonRetryLater, model.ReasonImageUnavailable:
		at = input.Record.NextAttempt
	case model.ReasonStopping:
		at = input.NextStop()
	case model.ReasonSwitching:
		at = input.NextSwitch()
	default:
		if at = input.NextChange(); at.IsZero() || decision.Action != planner.ActionNone {
			return sweepInterval
		}
	}
	return max(at.Sub(input.Now), 100*time.Millisecond)
}

func (e *Engine) fail(ctx context.Context, step string, err error) {
	if ctx.Err() != nil {
		return
	}
	e.log.Error("cannot "+step, "error", err)
	e.publish(nil, model.ReasonStateUnwritable)
}

func (e *Engine) publish(statuses map[string]model.WorkloadStatus, problem model.Reason) {
	e.mutex.Lock()
	e.statuses, e.problem = statuses, problem
	e.mutex.Unlock()
	if e.changed != nil {
		e.changed()
	}
}

func newOperationID() string { return uuid.NewString() }
