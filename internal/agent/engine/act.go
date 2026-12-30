package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// result is the end of one runtime call.
type result struct {
	workload store.Workload
	action   planner.Action
	digest   string
	err      error
}

// act takes the step that the planner chose. An error means that the state cannot be saved.
func (e *Engine) act(ctx context.Context, workload store.Workload, input planner.Input, decision planner.Decision) error {
	record := workload.Record
	switch decision.Action {
	case planner.ActionClearOperation:
		e.Wake()
		return e.store.SaveRecord(ctx, workload.Intent, record.Clear(decision.Reached, workload.Intent))
	case planner.ActionReject:
		e.log.Warn("the new version failed", "workload", workload.Intent.Stack+"/"+workload.Intent.Name, "generation", workload.Intent.Generation, "reason", decision.Detail)
		e.Wake()
		return e.store.SaveRecord(ctx, workload.Intent, record.Reject(decision))
	case planner.ActionFinish:
		e.Wake()
		err := e.store.Finish(ctx, workload.Intent)
		if e.removed != nil {
			e.removed()
		}
		return err
	case planner.ActionPull:
		if e.count(planner.ActionPull) < maximumPulls {
			e.launch(ctx, workload, decision, pullTimeout)
		}
		return nil
	case planner.ActionBlock:
		if decision.Reason == model.ReasonCrashLoop && !record.CrashLoop {
			record.CrashLoop = true
			return e.store.SaveRecord(ctx, workload.Intent, record)
		}
		return nil
	case planner.ActionNone, planner.ActionWait:
		if decision.ResetCounters {
			return e.store.SaveRecord(ctx, workload.Intent, record.ResetCounters())
		}
		return nil
	}
	if !decision.Action.Changes() || len(e.busy)-e.count(planner.ActionPull) >= maximumChanges {
		return nil
	}
	// The record must be on disk before the call, because the call may outlive this process.
	workload.Record = record.Begin(newOperationID(), decision, input.Now)
	if err := e.store.SaveRecord(ctx, workload.Intent, workload.Record); err != nil {
		return err
	}
	e.launch(ctx, workload, decision, changeTimeout)
	return nil
}

func (e *Engine) count(action planner.Action) int {
	total := 0
	for _, running := range e.busy {
		if running == action {
			total++
		}
	}
	return total
}

func (e *Engine) launch(ctx context.Context, workload store.Workload, decision planner.Decision, timeout time.Duration) {
	e.busy[workload.Intent.WorkloadID] = decision.Action
	if decision.Action == planner.ActionThaw {
		e.breakStill(workload.Intent.WorkloadID)
	}
	e.log.Info("change", "workload", workload.Intent.Stack+"/"+workload.Intent.Name, "generation", workload.Intent.Generation, "action", decision.Action)
	e.workers.Go(func() {
		callContext := ctx
		if decision.Action != planner.ActionPull && decision.Action != prepareAction {
			// A stop of the agent must not cut off a change, because its result would be unknown.
			callContext = context.WithoutCancel(ctx)
		}
		callContext, cancel := context.WithTimeout(callContext, timeout)
		defer cancel()
		finished := result{workload: workload, action: decision.Action}
		finished.digest, finished.err = e.call(callContext, workload, decision)
		if finished.err != nil && callContext.Err() == context.Canceled {
			return // the stop of the agent cut off a pull, so this is no failed attempt
		}
		e.results <- finished
	})
}

func (e *Engine) call(ctx context.Context, workload store.Workload, decision planner.Decision) (string, error) {
	if workload.Intent.IsVM() {
		if decision.Action == planner.ActionPull {
			return e.createDisk(ctx, workload.Intent)
		}
		return "", e.callVM(ctx, workload.Intent, decision)
	}
	switch decision.Action {
	case prepareAction:
		return "", e.startPreparation(ctx, workload.Intent, decision.Target, workload.Record.Preparation.ID)
	case planner.ActionPull:
		if workload.Digest != "" {
			return e.containers.Pull(ctx, workload.Digest)
		}
		return e.containers.Pull(ctx, workload.Intent.Container.Image)
	case planner.ActionCreate:
		return "", e.create(ctx, workload)
	case planner.ActionStart:
		return "", e.containers.Start(ctx, decision.Target)
	case planner.ActionStop:
		return "", e.containers.Stop(ctx, decision.Target)
	case planner.ActionKill:
		return "", e.containers.Kill(ctx, decision.Target)
	case planner.ActionDelete:
		return "", e.containers.Delete(ctx, decision.Target)
	case planner.ActionFreeze:
		return "", e.containers.Freeze(ctx, decision.Target)
	case planner.ActionThaw:
		return "", e.containers.Thaw(ctx, decision.Target)
	case planner.ActionSetRestart:
		return "", e.containers.SetRestartPolicy(ctx, decision.Target, workload.Intent.RestartPolicy())
	}
	return "", fmt.Errorf("%w: %s is not a call", runtime.ErrRefused, decision.Action)
}

func (e *Engine) create(ctx context.Context, workload store.Workload) error {
	secrets, err := e.store.Secrets(ctx)
	if err != nil {
		return err
	}
	request, err := e.request(workload.Intent, workload.Digest, secrets)
	if err != nil {
		return err
	}
	_, err = e.containers.Create(ctx, request)
	return err
}

// request adds the values of the secrets to the settings of a container.
func (e *Engine) request(intent model.Intent, image string, secrets map[string]model.Secret) (request runtime.CreateRequest, err error) {
	request = runtime.CreateRequest{
		Authority: e.authority, Intent: intent, Image: image,
		Environment: map[string]string{}, SecretFiles: map[string][]byte{}, Secrets: map[string]uint64{},
	}
	secret := func(name string) ([]byte, error) {
		value, found := secrets[name]
		if !found {
			return nil, fmt.Errorf("%w: the secret %s does not exist", runtime.ErrRefused, name)
		}
		request.Secrets[name] = value.Version
		return value.Value, nil
	}
	for name, value := range intent.Container.Environment {
		request.Environment[name] = value.Text
		if value.Secret != "" {
			content, err := secret(value.Secret)
			if err != nil {
				return request, err
			}
			request.Environment[name] = string(content)
		}
	}
	for _, mount := range intent.Container.Mounts {
		if mount.Secret != "" {
			if request.SecretFiles[mount.Path], err = secret(mount.Secret); err != nil {
				return request, err
			}
		}
	}
	return request, nil
}

// finish saves the end of a call. A failed save leaves the operation open, so the next pass
// observes the workload before it acts again.
func (e *Engine) finish(ctx context.Context, finished result) {
	intent, record := finished.workload.Intent, finished.workload.Record
	delete(e.busy, intent.WorkloadID)
	if p := record.Preparation; p != nil && !p.Done {
		// Only a fresh observation can settle a lost reply, including one from Delete.
		if finished.err != nil {
			e.log.Warn("pre-deploy call failed", "action", finished.action, "workload", intent.WorkloadID)
		}
		return
	}
	var err error
	switch {
	case finished.err != nil:
		e.log.Warn("the change failed", "workload", intent.Stack+"/"+intent.Name, "action", finished.action, "error", finished.err)
		if errors.Is(finished.err, runtime.ErrImageUnavailable) {
			record = record.FailDownload(finished.err.Error(), time.Now())
		} else {
			record = record.Fail(finished.err.Error(), errors.Is(finished.err, runtime.ErrRefused), time.Now())
		}
		err = e.store.SaveRecord(ctx, intent, record)
		if errors.Is(finished.err, runtime.ErrImageMissing) {
			err = errors.Join(err, e.store.ForgetImage(ctx, intent))
		}
	case finished.action == planner.ActionPull && intent.IsVM():
		err = e.store.CompleteDisk(ctx, intent.DiskName(), intent.WorkloadID, finished.digest)
	case finished.action == planner.ActionPull:
		err = e.store.SaveDigest(ctx, intent, finished.digest)
	default:
		err = e.store.SaveRecord(ctx, intent, record.Succeed(intent))
	}
	if err != nil {
		e.fail(ctx, "save the end of a change", err)
	}
}
