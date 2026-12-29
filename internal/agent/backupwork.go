package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	// helperTimeout is above the time of a first backup through a slow connection.
	helperTimeout = 24 * time.Hour
	// stopMargin is the time beyond the longest stop_timeout of a stack.
	stopMargin = time.Minute
)

// create makes one backup and saves its result. It returns an error only when the result was not saved.
func (b *backups) create(ctx context.Context, stack model.StackBackup) error {
	result, failed := b.copy(ctx, stack)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	statuses, err := b.store.BackupStatuses(ctx)
	if err != nil {
		return err
	}
	status := statuses[stack.Repository.Path]
	status.Path, status.Error, status.FailedAt, status.FailedPlan = stack.Repository.Path, "", time.Time{}, ""
	if result.Backups != nil {
		status.Backups = result.Backups
	}
	if failed != nil {
		b.log.Error("a backup failed", "stack", stack.Stack, "error", failed)
		status.Error, status.FailedAt, status.FailedPlan = failed.Error(), time.Now(), stack.Digest()
	}
	return b.store.SaveBackupStatus(ctx, status)
}

func (b *backups) copy(ctx context.Context, stack model.StackBackup) (backup.Result, error) {
	intents, err := b.stack(ctx, stack.Stack)
	if err != nil {
		return backup.Result{}, err
	}
	job := backup.Job{Repository: stack.Repository, Create: &backup.CreateJob{
		// The end keeps two backups of one second apart.
		ID: time.Now().UTC().Format("20060102-150405-") + strings.ToLower(rand.Text()[:4]), Manifest: stack.Manifest, Keep: stack.Keep,
	}}
	workloadIDs := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(stack.Dumps)) {
		index := slices.IndexFunc(intents, func(intent model.Intent) bool { return intent.Name == name })
		if index < 0 {
			return backup.Result{}, fmt.Errorf("the dump of %s: this node does not know the workload", name)
		}
		// A database that the user stopped cannot write a dump. Its volume is complete.
		if intents[index].Desired == model.DesiredRunning {
			job.Create.Dumps, workloadIDs[name] = append(job.Create.Dumps, name), intents[index].WorkloadID
		}
	}
	for _, volume := range stack.Volumes {
		job.Create.Volumes = append(job.Create.Volumes, volume.Name)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	pause := &pause{limit: time.Duration(stack.FreezeLimit), exceeded: cancel}
	defer pause.end()
	return b.work(ctx, job, backup.Agent{
		Dump: func(ctx context.Context, workload string, output io.Writer) error {
			return b.dump(ctx, workload, workloadIDs[workload], stack.Dumps[workload], output)
		},
		Freeze: func(ctx context.Context) error {
			return pause.begin(func() (func() error, error) {
				writers, err := b.writers(ctx, stack)
				if err != nil {
					return nil, err
				}
				return b.engine.Freeze(ctx, writers)
			})
		},
		Thaw: func(context.Context) error { return pause.end() },
	}, stack.Volumes, true)
}

// writers returns the workloads that mount a volume of the backup.
func (b *backups) writers(ctx context.Context, stack model.StackBackup) (ids []string, err error) {
	intents, err := b.stack(ctx, stack.Stack)
	for _, intent := range intents {
		if slices.ContainsFunc(intent.Volumes, func(volume model.Volume) bool { return slices.Contains(stack.Volumes, volume) }) {
			ids = append(ids, intent.WorkloadID)
		}
	}
	return ids, err
}

func (b *backups) dump(ctx context.Context, name, workloadID string, command []string, output io.Writer) error {
	container, done, err := b.engine.Awake(ctx, workloadID)
	if err != nil {
		return fmt.Errorf("the dump of %s: %w", name, err)
	}
	defer done()
	if err := b.engine.AwaitHealthy(ctx, workloadID); err != nil {
		return fmt.Errorf("the dump of %s: %w", name, err)
	}
	var problem runtime.LastText
	exitCode, err := b.containers.Exec(ctx, container, runtime.ExecRequest{Command: command, Input: strings.NewReader(""), Output: output, ErrorOutput: &problem})
	if err == nil && exitCode != 0 {
		err = fmt.Errorf("the command ended with status %d: %s", exitCode, strings.TrimSpace(problem.String()))
	}
	if err != nil {
		return fmt.Errorf("the dump of %s: %w", name, err)
	}
	return nil
}

// pause is the time in which a backup keeps containers frozen.
type pause struct {
	limit    time.Duration
	exceeded context.CancelCauseFunc

	mutex   sync.Mutex
	timer   *time.Timer
	release func() error
	ended   bool
	// failed is why the copy is worthless, although a late helper could still finish it.
	failed error
}

func (p *pause) begin(freeze func() (func() error, error)) error {
	p.mutex.Lock()
	p.timer = time.AfterFunc(p.limit, p.giveUp)
	p.mutex.Unlock()
	release, err := freeze()
	if err != nil {
		return err
	}
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.ended {
		// The backup is over, so nobody else thaws them.
		return errors.Join(errors.New("the backup ended"), release())
	}
	p.release = release
	return nil
}

// giveUp thaws the containers at once, before the helper is gone.
func (p *pause) giveUp() {
	failed := fmt.Errorf("the containers were frozen for longer than freeze_limit, which is %s", model.Duration(p.limit))
	p.mutex.Lock()
	p.failed = failed
	p.mutex.Unlock()
	p.end()
	p.exceeded(failed)
}

// end lets the containers continue. A second call does nothing.
func (p *pause) end() error {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.ended = true
	if p.timer != nil {
		p.timer.Stop()
	}
	if p.release != nil {
		p.failed = errors.Join(p.failed, p.release())
		p.release = nil
	}
	return p.failed
}

func (b *backups) restore(ctx context.Context, progress *store.BackupProgress) error {
	request := progress.Request
	var names []string
	for _, volume := range request.Volumes {
		names = append(names, volume.Name)
		if volume.Managed && !progress.Swapping {
			if err := b.ensureVolume(ctx, volume); err != nil {
				return err
			}
		}
	}
	if !progress.Swapping {
		job := backup.Job{Repository: request.Repository, Restore: &backup.RestoreJob{BackupID: request.BackupID, ID: request.ID, Volumes: names}}
		if _, err := b.work(ctx, job, backup.Agent{}, request.Volumes, false); err != nil {
			return err
		}
	}
	intents, err := b.stack(ctx, request.Stack)
	if err != nil {
		return err
	}
	release, err := b.stop(ctx, intents)
	if err != nil {
		return err
	}
	// From here on, a crash must not let the containers start between two moves.
	progress.Swapping = true
	if err := b.store.SaveBackupProgress(ctx, *progress); err != nil {
		progress.Swapping = false
		return errors.Join(err, release())
	}
	if _, err := b.work(ctx, backup.Job{Swap: &backup.SwapJob{ID: request.ID, Volumes: names}}, backup.Agent{}, request.Volumes, false); err != nil {
		return err // the containers stay stopped
	}
	if err := b.saveReplaced(ctx, request.Repository.Path, time.Now()); err != nil {
		return err
	}
	return release()
}

// stop ends the containers of a stack with the normal request and waits for them.
func (b *backups) stop(ctx context.Context, intents []model.Intent) (release func() error, err error) {
	timeout := stopMargin
	for _, intent := range intents {
		timeout = max(timeout, time.Duration(intent.StopTimeout)+stopMargin)
	}
	// Containers stop one after the other when they need each other.
	ctx, cancel := context.WithTimeout(ctx, timeout*time.Duration(max(1, len(intents))))
	defer cancel()
	return b.engine.Stop(ctx, identifiers(intents))
}

func (b *backups) extract(ctx context.Context, request model.BackupRequest) error {
	// The user prepares the directory, because a missing one can mean a missing disk.
	if _, err := os.Stat(request.Directory); err != nil {
		return err
	}
	uuid, err := b.filesystem(request.Directory)
	if err != nil {
		return err
	}
	job := backup.Job{Repository: request.Repository, Extract: &backup.ExtractJob{
		BackupID: request.BackupID, Node: request.Node, Directory: request.Directory, FilesystemUUID: uuid,
	}}
	_, err = b.help(ctx, job, backup.Agent{}, []runtime.HelperDirectory{{Source: request.Directory, Path: backup.TargetDirectory}})
	return err
}

func (b *backups) discard(ctx context.Context, request model.BackupRequest) error {
	job := backup.Job{Discard: &backup.DiscardJob{}}
	for _, volume := range request.Volumes {
		job.Discard.Volumes = append(job.Discard.Volumes, volume.Name)
	}
	if _, err := b.work(ctx, job, backup.Agent{}, request.Volumes, false); err != nil {
		return err
	}
	return b.saveReplaced(ctx, request.Repository.Path, time.Time{})
}

func (b *backups) saveReplaced(ctx context.Context, path string, at time.Time) error {
	statuses, err := b.store.BackupStatuses(ctx)
	if err != nil {
		return err
	}
	status := statuses[path]
	status.Path, status.ReplacedAt = path, at
	return b.store.SaveBackupStatus(ctx, status)
}

// work runs a helper on volumes that are ready.
func (b *backups) work(ctx context.Context, job backup.Job, agent backup.Agent, volumes []model.Volume, readOnly bool) (backup.Result, error) {
	var directories []runtime.HelperDirectory
	for _, volume := range volumes {
		if problem := b.checkVolume(volume); problem != "" {
			return backup.Result{}, fmt.Errorf("the volume %s: %s", volume.Name, problem)
		}
		directories = append(directories, runtime.HelperDirectory{Source: volume.Directory, Volume: volume.Existing, Path: filepath.Join(backup.VolumeDirectory, volume.Name), ReadOnly: readOnly})
	}
	return b.help(ctx, job, agent, directories)
}

func (b *backups) help(ctx context.Context, job backup.Job, agent backup.Agent, directories []runtime.HelperDirectory) (result backup.Result, err error) {
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	name := runtime.HelperWorker
	if job.Read != nil {
		name = runtime.HelperReader
	}
	socket := filepath.Join(b.directory, name)
	if err := os.MkdirAll(socket, 0o700); err != nil {
		return backup.Result{}, err
	}
	agent.Snapshot = b.snapshot
	var unreachable atomic.Pointer[string]
	if node := job.Repository.Node; node != nil {
		connections := &http.Transport{DialContext: b.dialer(*node, job.Repository.Path), MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute}
		defer connections.CloseIdleConnections()
		agent.Blobs = &httputil.ReverseProxy{
			Rewrite:   func(request *httputil.ProxyRequest) { request.Out.URL.Scheme, request.Out.URL.Host = "http", "backups" },
			Transport: connections,
			ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, err error) {
				problem := strings.TrimSpace(err.Error())
				unreachable.Store(&problem)
				http.Error(writer, problem, http.StatusBadGateway)
			},
		}
		if bytes.Equal(node.Key, b.key.Public()) {
			if agent.Blobs, err = b.forNode(b.key.Public(), job.Repository.Path); err != nil {
				return backup.Result{}, err
			}
		}
	}
	directories = append(directories, runtime.HelperDirectory{Source: socket, Path: backup.SocketDirectory})
	result, err = backup.Do(ctx, socket, job, agent, func(ctx context.Context) error {
		return b.containers.RunHelper(ctx, runtime.HelperRequest{Name: name, Command: backup.Command, Directories: directories, MemoryBytes: backup.MemoryBytes})
	})
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	// Kopia puts names of its own around the problem.
	if problem := unreachable.Load(); err != nil && problem != nil && strings.Contains(err.Error(), *problem) {
		err = errors.New("the target cannot be used: " + *problem)
	}
	return result, err
}

func (b *backups) snapshot() (io.ReadCloser, error) {
	at, err := b.snapshots.Newest()
	if err != nil || at.IsZero() {
		return nil, err
	}
	return b.snapshots.Open(at)
}
