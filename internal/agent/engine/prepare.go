package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

const prepareAction planner.Action = "PREPARE"

type preparation struct {
	id, image  string
	generation uint64
	received   time.Time
}

// Prepare queues at most one command for a saved app. The engine owns admission and execution.
func (e *Engine) Prepare(workload string, generation uint64, id, image string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	status, found := e.statuses[workload]
	if !found || status.AcceptedGeneration != generation || status.Operation != "" || id == "" || status.PreparationID == id || e.preparations[workload].id != "" {
		return
	}
	e.preparations[workload] = preparation{id: id, image: image, generation: generation, received: time.Now()}
	e.Wake()
}

// prepare replaces the normal action for this workload while the command can still run.
func (e *Engine) prepare(ctx context.Context, workload *store.Workload, input planner.Input, seen observation) (bool, error) {
	intent := workload.Intent
	id := intent.WorkloadID
	p := workload.Record.Preparation
	if p != nil && !p.Done {
		if !input.Fresh || input.Hold != model.ReasonNone || len(e.busy)-e.count(planner.ActionPull) >= maximumChanges {
			return true, nil
		}
		return true, e.observePreparation(ctx, *workload, seen.containers[id+".before."+p.ID], seen.at)
	}
	e.mutex.Lock()
	request, requested := e.preparations[id]
	if requested {
		delete(e.preparations, id)
	}
	e.mutex.Unlock()
	if !requested || p != nil && p.ID == request.id {
		return false, nil
	}
	p = &planner.Preparation{ID: request.id}
	workload.Record.Preparation = p
	switch {
	case intent.Generation != request.generation || intent.Container == nil || intent.Container.Build == nil || intent.Container.Build.BeforeDeploy == nil || intent.Desired != model.DesiredRunning:
		p.Exit = "the app changed before the command could start"
	case !input.Fresh || input.Hold != model.ReasonNone || input.Still || input.KeepStopped || input.Record.Operation != nil || input.VolumeProblem != "" || input.ReplacedRuns:
		p.Exit = "the app is not ready for a pre-deploy command"
	case input.DependencyProblem != "":
		p.Exit = input.DependencyProblem
	case len(e.busy)-e.count(planner.ActionPull) >= maximumChanges:
		p.Exit = "the app node is busy"
	default:
		p.Deadline = request.received.Add(time.Duration(intent.Container.Build.BeforeDeploy.Timeout))
		if !time.Now().Before(p.Deadline) {
			p.Exit = "timed out"
		}
	}
	p.Done = p.Exit != ""
	if err := e.store.SaveRecord(ctx, intent, workload.Record); err != nil {
		return true, err
	}
	if !p.Done {
		e.launch(ctx, *workload, planner.Decision{Action: prepareAction, Target: request.image}, time.Until(p.Deadline))
	} else {
		e.Wake()
	}
	return true, nil
}

// A distinct workload ID and name keep the command out of the serving instances and their DNS alias.
func (e *Engine) startPreparation(ctx context.Context, intent model.Intent, image, id string) error {
	digest, err := e.containers.Pull(ctx, image)
	if err != nil {
		return err
	}
	secrets, err := e.store.Secrets(ctx)
	if err != nil {
		return err
	}
	container := *intent.Container
	container.Command, container.Arguments = container.Build.BeforeDeploy.Run, nil
	container.Ports = nil
	container.Mounts = slices.DeleteFunc(slices.Clone(container.Mounts), func(m model.Mount) bool { return m.Secret == "" })
	intent.Container, intent.Volumes, intent.Health = &container, nil, nil
	workload := intent.WorkloadID
	intent.WorkloadID += ".before." + id
	intent.Name += ".before"
	request, err := e.request(intent, digest, secrets)
	if err != nil {
		return err
	}
	containerID, err := e.containers.Create(ctx, request)
	if err != nil {
		return err
	}
	current, err := e.intent(ctx, workload)
	if err != nil {
		return err
	}
	holds, err := e.store.Holds(ctx)
	if err != nil {
		return err
	}
	if paused, _ := e.pause(); paused != model.ReasonNone || len(holds) > 0 || current.Generation != intent.Generation {
		return errors.New("the app changed or the node is on hold")
	}
	return e.containers.Start(ctx, containerID)
}

func (e *Engine) observePreparation(ctx context.Context, workload store.Workload, instances []model.Instance, now time.Time) error {
	p := workload.Record.Preparation
	if len(instances) == 0 {
		if p.Exit == "" {
			p.Exit = "unknown"
		}
		p.Done = true
		e.Wake()
		return e.store.SaveRecord(ctx, workload.Intent, workload.Record)
	}
	if len(instances) != 1 {
		return errors.New("multiple containers for one pre-deploy command")
	}
	instance := instances[0]
	switch instance.State {
	case model.ObservedCreated, model.ObservedStopped:
		if p.Exit == "" {
			switch {
			case instance.StartedAt.IsZero() || instance.State == model.ObservedCreated:
				p.Exit = "unknown"
			case instance.FinishedAt.After(p.Deadline) || instance.FinishedAt.IsZero() && !now.Before(p.Deadline):
				p.Exit = "timed out"
			case instance.ExitCode != 0:
				p.Exit = fmt.Sprintf("exit code %d", instance.ExitCode)
			default:
				p.Exit = "success"
			}
			if err := e.store.SaveRecord(ctx, workload.Intent, workload.Record); err != nil {
				return err
			}
		}
		e.launch(ctx, workload, planner.Decision{Action: planner.ActionDelete, Target: instance.RuntimeID}, changeTimeout)
	case model.ObservedRunning:
		if !now.Before(p.Deadline) && p.Exit == "" {
			p.Exit = "timed out"
			if err := e.store.SaveRecord(ctx, workload.Intent, workload.Record); err != nil {
				return err
			}
			e.launch(ctx, workload, planner.Decision{Action: planner.ActionStop, Target: instance.RuntimeID}, changeTimeout)
		}
	}
	return nil
}
