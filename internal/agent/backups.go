package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/engine"
	"github.com/kodykebab/firekeeper/internal/agent/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/snapshot"
)

const (
	// backupInterval is how often the agent looks at the clock, which can jump.
	backupInterval = time.Minute
	backupRetry    = time.Hour
)

// backups carries out the plan of the controller, one backup or restore at a time.
type backups struct {
	store      *store.Store
	engine     *engine.Engine
	containers runtime.Containers
	key        identity.Key
	directory  string
	// volumeDirectory is where the agent creates volumes, or empty.
	volumeDirectory string
	snapshots       snapshot.Directory
	log             *slog.Logger
	checkVolume     func(model.Volume) string
	ensureVolume    func(context.Context, model.Volume) error
	filesystem      func(directory string) (uuid string, err error)
	changed         func()
	// due gets a value when there can be new work.
	due chan struct{}
	// reading holds a value while a user reads a backup.
	reading chan struct{}

	mutex sync.Mutex
	// running is empty while nothing runs.
	running model.BackupStatus
	// endCheck ends the last check that nobody asked for.
	endCheck context.CancelFunc
}

// save takes a new plan.
func (b *backups) save(ctx context.Context, message *pb.BackupPlan) error {
	var plan model.BackupPlan
	if err := json.Unmarshal(message.GetContent(), &plan); err != nil {
		return err
	}
	if err := b.store.SaveBackupPlan(ctx, plan); err != nil {
		return err
	}
	b.mutex.Lock()
	if len(plan.Requests) > 0 && b.endCheck != nil {
		b.endCheck()
	}
	b.mutex.Unlock()
	b.wake()
	return nil
}

// wake asks for a look at the work soon. It never blocks.
func (b *backups) wake() {
	select {
	case b.due <- struct{}{}:
	default:
	}
}

// resume keeps the containers of an interrupted restore stopped. It runs before the engine.
func (b *backups) resume(ctx context.Context) error {
	saved, err := b.store.BackupProgress(ctx)
	if err != nil {
		return err
	}
	for _, progress := range saved {
		if !progress.Swapping || progress.Done {
			continue
		}
		workloads, err := b.stack(ctx, progress.Request.Stack)
		if err != nil {
			return err
		}
		b.engine.KeepStopped(identifiers(workloads))
	}
	return nil
}

func (b *backups) run(ctx context.Context) {
	if err := b.containers.RemoveHelpers(ctx); err != nil && ctx.Err() == nil {
		b.log.Warn("cannot remove the helpers of the last agent", "error", err)
	}
	if err := b.cleanCheck(ctx); err != nil && ctx.Err() == nil {
		b.log.Error("cannot remove what is left of the check of a backup", "error", err)
	}
	for ctx.Err() == nil {
		worked, err := b.step(ctx)
		if err != nil && ctx.Err() == nil {
			b.log.Error("cannot continue with the backups", "error", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-b.due:
		case <-time.After(backupInterval):
		}
	}
}

// step does the next due thing, and reports whether there was one.
func (b *backups) step(ctx context.Context) (worked bool, err error) {
	holds, err := b.store.Holds(ctx)
	if err != nil || len(holds) > 0 {
		return false, err
	}
	plan, err := b.store.BackupPlan(ctx)
	if err != nil {
		return false, err
	}
	saved, err := b.store.BackupProgress(ctx)
	if err != nil {
		return false, err
	}
	// The controller can forget a restore that moves files. It must still be completed. When it cannot, the other stacks
	// go on, but nothing may use its volumes.
	var stuck error
	for _, progress := range saved {
		if !progress.Swapping || progress.Done {
			continue
		}
		err := b.carryOut(ctx, plan, progress)
		if err == nil {
			return true, nil
		}
		stuck, plan = errors.Join(stuck, err), plan.Without(progress.Request)
	}
	for _, request := range plan.Requests {
		progress, known := saved[request.ID]
		if !known {
			progress = store.BackupProgress{Request: request}
		}
		if !progress.Done {
			return true, errors.Join(stuck, b.carryOut(ctx, plan, progress))
		}
	}
	statuses, err := b.store.BackupStatuses(ctx)
	if err != nil {
		return false, err
	}
	for _, stack := range plan.Stacks {
		if status := statuses[stack.Repository.Path]; !time.Now().Before(nextBackup(stack, status, time.Now())) {
			b.log.Info("a backup starts", "stack", stack.Stack)
			defer b.begin(stack.Repository.Path, model.BackupCreate)()
			return true, errors.Join(stuck, b.create(ctx, stack))
		}
	}
	for _, stack := range plan.Stacks {
		if checkDue(stack, statuses[stack.Repository.Path], time.Now()) {
			if ready, err := b.engine.HasImages(ctx, stack.Stack); err != nil {
				return false, err
			} else if !ready {
				continue // the containers of a new stack start one after the other
			}
			b.log.Info("the check of a backup starts", "stack", stack.Stack)
			defer b.begin(stack.Repository.Path, model.BackupTry)()
			return true, errors.Join(stuck, b.checkQuietly(ctx, stack))
		}
	}
	return false, errors.Join(stuck, b.deleteVolumes(ctx))
}

// nextBackup returns when the next backup is due. A stack without one is due at once.
func nextBackup(stack model.StackBackup, status model.BackupStatus, now time.Time) time.Time {
	var retry time.Time
	if !status.FailedAt.IsZero() && status.FailedPlan == stack.Digest() {
		retry = status.FailedAt.Add(backupRetry)
	}
	if len(status.Backups) == 0 {
		return retry
	}
	at, err := time.Parse("15:04", stack.At)
	if err != nil {
		at = time.Time{} // the controller checks it, so this is midnight at worst
	}
	last := status.Backups[0].At.In(now.Location())
	next := time.Date(last.Year(), last.Month(), last.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if !next.After(last) {
		next = time.Date(last.Year(), last.Month(), last.Day()+1, at.Hour(), at.Minute(), 0, 0, now.Location())
	}
	if status.FailedAt.After(last) && retry.After(next) {
		return retry
	}
	return next
}

// carryOut does one request and saves its end. Only a restore that began to move files starts again after a failure.
func (b *backups) carryOut(ctx context.Context, plan model.BackupPlan, progress store.BackupProgress) error {
	request := progress.Request
	b.log.Info("a request about backups starts", "action", request.Action, "stack", request.Stack)
	err := b.act(ctx, plan, &progress)
	if ctx.Err() != nil {
		return ctx.Err() // it starts again with the agent
	}
	progress.Error = ""
	if err != nil {
		b.log.Error("a request about backups failed", "action", request.Action, "stack", request.Stack, "error", err)
		progress.Error = err.Error()
	}
	progress.Done = err == nil || !progress.Swapping
	if saved := b.store.SaveBackupProgress(ctx, progress); saved != nil {
		return saved
	}
	b.changed()
	if !progress.Done {
		return fmt.Errorf("the restore of %s is not complete, and its containers stay stopped: %w", request.Stack, err)
	}
	return nil
}

func (b *backups) act(ctx context.Context, plan model.BackupPlan, progress *store.BackupProgress) error {
	request := progress.Request
	defer b.begin(request.Repository.Path, request.Action)()
	switch request.Action {
	case model.BackupCreate, model.BackupTry:
		index := slices.IndexFunc(plan.Stacks, func(stack model.StackBackup) bool { return stack.Stack == request.Stack })
		if index < 0 {
			return errors.New("the manifest of the stack names no backup target any more")
		}
		work := b.create
		if request.Action == model.BackupTry {
			work = b.check
		}
		if err := work(ctx, plan.Stacks[index]); err != nil {
			return err
		}
		statuses, err := b.store.BackupStatuses(ctx)
		if err != nil {
			return err
		}
		status := statuses[request.Repository.Path]
		text := status.Error
		if request.Action == model.BackupTry {
			if status.Check == nil {
				return errors.New("the stack has no backup yet")
			}
			text = status.Check.Error
		}
		if text != "" {
			return errors.New(text)
		}
		return nil
	case model.BackupRestore:
		return b.restore(ctx, progress)
	case model.BackupExtract:
		return b.extract(ctx, request)
	case model.BackupDiscard:
		return b.discard(ctx, request)
	}
	return errors.New("this version of the agent does not know the action " + string(request.Action))
}

// begin shows the work in the reports until the returned function runs.
func (b *backups) begin(path string, action model.BackupAction) (end func()) {
	b.show(model.BackupStatus{Path: path, Running: action, Since: time.Now()})
	return func() { b.show(model.BackupStatus{}) }
}

func (b *backups) show(running model.BackupStatus) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.running = running
	b.changed()
}

// report returns the state of the repositories that this node uses.
func (b *backups) report(ctx context.Context) (report model.BackupReport, err error) {
	plan, err := b.store.BackupPlan(ctx)
	if err != nil {
		return report, err
	}
	statuses, err := b.store.BackupStatuses(ctx)
	if err != nil {
		return report, err
	}
	saved, err := b.store.BackupProgress(ctx)
	if err != nil {
		return report, err
	}
	b.mutex.Lock()
	running := b.running
	b.mutex.Unlock()
	for _, stack := range plan.Stacks {
		status := statuses[stack.Repository.Path]
		status.Path, status.NextAt = stack.Repository.Path, nextBackup(stack, status, time.Now())
		if running.Path == status.Path {
			status.Running, status.Since = running.Running, running.Since
		}
		report.Statuses = append(report.Statuses, status)
	}
	for _, request := range plan.Requests {
		progress := saved[request.ID]
		report.Requests = append(report.Requests, model.BackupRequestStatus{ID: request.ID, Done: progress.Done, Error: progress.Error})
	}
	return report, nil
}

// stack returns the workloads of a stack.
func (b *backups) stack(ctx context.Context, name string) ([]model.Intent, error) {
	workloads, err := b.store.Workloads(ctx)
	if err != nil {
		return nil, err
	}
	var intents []model.Intent
	for _, workload := range workloads {
		if workload.Intent.Stack == name && !workload.Finished {
			intents = append(intents, workload.Intent)
		}
	}
	return intents, nil
}

func identifiers(intents []model.Intent) (ids []string) {
	for _, intent := range intents {
		ids = append(ids, intent.WorkloadID)
	}
	return ids
}
