package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// copyPeriod is how long a copy without a health check must run.
	copyPeriod = 10 * time.Second
	copyPoll   = time.Second
	// A copy that ends starts again after copyPause, because an app can end while its database is not ready yet.
	copyPause    = 5 * time.Second
	copyRestarts = 3
)

// ErrNoImage means that a container of the stack never started here.
var ErrNoImage = errors.New("its image is not on this node")

// copied is the second container of a workload.
type copied struct {
	intent model.Intent
	start  func(context.Context) (id string, err error)
	id     string // empty before the start
	// begunAt is the first start, and startedAt the last one.
	begunAt, startedAt time.Time
	endedAt            time.Time
	restarts           int
	works              bool
}

// TryCopies starts a second container for each service of a stack, on the volumes that place returns. The copies reach
// only each other. It returns nil when all of them work at the same time, and otherwise says which one does not. The
// caller removes the copies.
func (e *Engine) TryCopies(ctx context.Context, stack string, place func(model.Volume) model.Volume) error {
	services, err := e.services(ctx, stack)
	if err != nil {
		return err
	}
	copies := map[string]*copied{}
	for _, workload := range services {
		copies[workload.Intent.Name] = &copied{intent: workload.Intent, start: func(ctx context.Context) (string, error) {
			return e.startCopy(ctx, workload, place)
		}}
	}
	return e.waitForCopies(ctx, copies)
}

// StartTestDatabases starts an empty copy of each database for the tests of an app, and waits until all of them work. The
// databases can belong to another node. The caller removes the copies.
func (e *Engine) StartTestDatabases(ctx context.Context, databases []model.Intent, secrets map[string]model.Secret) error {
	copies := map[string]*copied{}
	for _, intent := range databases {
		copies[intent.Name] = &copied{intent: intent, start: func(ctx context.Context) (string, error) {
			image, err := e.containers.Pull(ctx, intent.Container.Image)
			if err != nil {
				return "", fmt.Errorf("download its image: %w", err)
			}
			request, err := e.request(intent, image, secrets)
			if err != nil {
				return "", err
			}
			return e.containers.StartTestDatabase(ctx, request)
		}}
	}
	return e.waitForCopies(ctx, copies)
}

// waitForCopies starts the copies in their order. It returns nil when all of them work at the same time.
func (e *Engine) waitForCopies(ctx context.Context, copies map[string]*copied) error {
	tick := time.NewTicker(copyPoll)
	defer tick.Stop()
	for {
		working := 0
		for name, one := range copies {
			if err := e.advanceCopy(ctx, copies, one); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if one.works {
				working++
			}
		}
		if working == len(copies) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// HasImages reports whether each service of a stack has an image here, so that a copy can start.
func (e *Engine) HasImages(ctx context.Context, stack string) (bool, error) {
	_, err := e.services(ctx, stack)
	if errors.Is(err, ErrNoImage) {
		return false, nil
	}
	return err == nil, err
}

func (e *Engine) services(ctx context.Context, stack string) ([]store.Workload, error) {
	workloads, err := e.store.Workloads(ctx)
	if err != nil {
		return nil, err
	}
	var services []store.Workload
	for _, workload := range workloads {
		if workload.Finished || workload.Intent.Stack != stack || !workload.Intent.IsService() {
			continue
		}
		if workload.Digest == "" || workload.ImageMissing {
			return nil, fmt.Errorf("%s: %w", workload.Intent.Name, ErrNoImage)
		}
		services = append(services, workload)
	}
	return services, nil
}

// advanceCopy starts the copy when it can, starts it again when it ended, and looks whether it works. An error is final.
func (e *Engine) advanceCopy(ctx context.Context, copies map[string]*copied, one *copied) (err error) {
	one.works = false
	now := time.Now()
	if one.id == "" {
		if !one.canStart(copies) {
			return nil
		}
		one.id, err = one.start(ctx)
		one.begunAt = time.Now()
		one.startedAt = one.begunAt
		return err
	}
	seen, err := e.containers.Copy(ctx, one.id)
	if err != nil {
		return err
	}
	switch {
	case seen.State == model.ObservedRunning:
		one.works = e.copyWorks(ctx, one, seen)
	case one.endedAt.Before(one.startedAt) && one.restarts == copyRestarts:
		return fmt.Errorf("it ended with status %d", seen.ExitCode)
	case one.endedAt.Before(one.startedAt):
		one.endedAt = now
	case now.Sub(one.endedAt) >= copyPause:
		one.restarts++
		one.startedAt = now
		return e.containers.Start(ctx, one.id)
	}
	if !one.works && now.Sub(one.begunAt) >= healthyTimeout {
		return fmt.Errorf("it is not healthy after %s", model.Duration(healthyTimeout))
	}
	return nil
}

func (c *copied) canStart(copies map[string]*copied) bool {
	for name, condition := range c.intent.DependsOn {
		needed := copies[name]
		if needed == nil {
			continue // a task or a workload that the user stopped has no copy
		}
		if needed.id == "" || condition == model.ConditionHealthy && !needed.works {
			return false
		}
	}
	return true
}

func (e *Engine) startCopy(ctx context.Context, workload store.Workload, place func(model.Volume) model.Volume) (id string, err error) {
	secrets, err := e.store.Secrets(ctx)
	if err != nil {
		return "", err
	}
	request, err := e.request(workload.Intent, workload.Digest, secrets)
	if err != nil {
		return "", err
	}
	request.Intent.Volumes = nil
	for _, volume := range workload.Intent.Volumes {
		request.Intent.Volumes = append(request.Intent.Volumes, place(volume))
	}
	return e.containers.StartCopy(ctx, request)
}

func (e *Engine) copyWorks(ctx context.Context, one *copied, seen model.Instance) bool {
	switch check := one.intent.Health; {
	case check == nil:
		return time.Since(one.startedAt) >= copyPeriod
	case check.Kind == model.HealthRuntime:
		return seen.Health == model.HealthHealthy
	default:
		return probe(ctx, *check, one.id, e.containers.Dial) == nil
	}
}
