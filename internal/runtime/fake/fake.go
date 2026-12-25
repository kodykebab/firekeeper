// Package fake is a container runtime in memory. It can fail, delay, lose replies and change
// state on its own. It records every violation of the safety rules.
package fake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// Outcome says how one call behaves.
type Outcome struct {
	Delay time.Duration
	// Refuse makes the call fail without an effect.
	Refuse bool
	// LoseReply makes the call fail after its effect.
	LoseReply bool
}

// Containers implements runtime.Containers.
type Containers struct {
	mutex      sync.Mutex
	next       int
	instances  map[string]*instance
	names      map[string]string
	changed    chan struct{}
	inProgress map[string]bool
	violations []string
	calls      []string
	dropEvents bool
	images     map[string]bool
	services   map[string]func(net.Conn)

	// Plan chooses the outcome of each call. It runs under the lock. Before and After run around the effect of a
	// call, without the lock.
	Plan          func(call string) Outcome
	Before, After func(call string)
	// IgnoreStop makes containers of these workloads ignore the stop signal.
	IgnoreStop map[string]bool
	// AllowKill holds the workloads for which a forced stop was requested.
	AllowKill map[string]bool
}

type instance struct {
	model.Instance
	name        string
	environment map[string]string
	// foreign marks a container that Firekeeper must never touch.
	foreign bool
}

var errLost = errors.New("connection lost")

// New returns an empty runtime.
func New() *Containers {
	return &Containers{
		instances: map[string]*instance{}, names: map[string]string{}, inProgress: map[string]bool{},
		images: map[string]bool{}, services: map[string]func(net.Conn){},
		changed: make(chan struct{}, 1), IgnoreStop: map[string]bool{}, AllowKill: map[string]bool{},
	}
}

// List implements runtime.Containers.
func (c *Containers) List(ctx context.Context) ([]model.Instance, error) {
	if outcome := c.outcome("list"); outcome.Refuse {
		return nil, runtime.ErrRefused
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var result []model.Instance
	for _, instance := range c.instances {
		result = append(result, instance.Instance)
	}
	return result, nil
}

// Pull implements runtime.Containers.
func (c *Containers) Pull(ctx context.Context, image string) (string, error) {
	var digest string
	err := c.call(ctx, "pull", "", func() error {
		digest = image
		if !strings.Contains(image, "@") {
			digest += "@sha256:fake"
		}
		c.images[digest] = true
		return nil
	})
	return digest, err
}

// Create implements runtime.Containers.
func (c *Containers) Create(ctx context.Context, request runtime.CreateRequest) (string, error) {
	var id string
	workload := request.Intent.WorkloadID
	err := c.call(ctx, "create", workload, func() error {
		if !c.images[request.Image] {
			return runtime.ErrImageMissing
		}
		name := runtime.ContainerName(request.Intent)
		if _, used := c.names[name]; used {
			return fmt.Errorf("the name %s is in use", name)
		}
		c.next++
		id = "c" + strconv.Itoa(c.next)
		c.names[name] = id
		c.instances[id] = &instance{name: name, environment: request.Environment, Instance: model.Instance{
			RuntimeID: id, WorkloadID: workload, Authority: request.Authority, Generation: request.Intent.Generation,
			State: model.ObservedCreated, RawState: "created", ImageDigest: request.Image, Secrets: request.Secrets,
		}}
		return nil
	})
	return id, err
}

// Start implements runtime.Containers.
func (c *Containers) Start(ctx context.Context, id string) error {
	return c.call(ctx, "start", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil {
			return errors.New("no such container")
		}
		for _, other := range c.instances {
			if other.WorkloadID == target.WorkloadID && other != target && !other.foreign && other.State == model.ObservedRunning {
				c.violate("%s started while %s of the same workload runs", id, other.RuntimeID)
			}
		}
		if target.State != model.ObservedRunning {
			target.State, target.RawState, target.StartedAt = model.ObservedRunning, "running", time.Now()
		}
		return nil
	})
}

// Stop implements runtime.Containers.
func (c *Containers) Stop(ctx context.Context, id string) error {
	return c.call(ctx, "stop", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil || target.State != model.ObservedRunning {
			return errors.New("the container does not run")
		}
		if !c.IgnoreStop[target.WorkloadID] {
			target.State, target.RawState = model.ObservedStopped, "exited"
		}
		return nil
	})
}

// Kill implements runtime.Containers.
func (c *Containers) Kill(ctx context.Context, id string) error {
	return c.call(ctx, "kill", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil {
			return errors.New("no such container")
		}
		if !c.AllowKill[target.WorkloadID] {
			c.violate("%s was killed without a request", id)
		}
		target.State, target.RawState, target.ExitCode = model.ObservedStopped, "exited", 137
		return nil
	})
}

// Delete implements runtime.Containers.
func (c *Containers) Delete(ctx context.Context, id string) error {
	return c.call(ctx, "delete", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil {
			return errors.New("no such container")
		}
		if target.State == model.ObservedRunning {
			c.violate("%s was deleted while it runs", id)
		}
		c.drop(id)
		return nil
	})
}

// Dial implements runtime.Containers. The service of the workload answers.
func (c *Containers) Dial(ctx context.Context, id string, _ uint16) (net.Conn, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	target := c.instances[id]
	if target == nil || target.State != model.ObservedRunning || c.services[target.WorkloadID] == nil {
		return nil, errors.New("connection refused")
	}
	client, server := net.Pipe()
	go c.services[target.WorkloadID](server)
	return client, nil
}

// Logs implements runtime.Containers.
func (c *Containers) Logs(ctx context.Context, id string, follow bool, tail int, stdout, stderr io.Writer) error {
	for line := range tail {
		if _, err := fmt.Fprintf(stdout, "%s line %d\n", id, line); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(stderr, "a warning"); err != nil {
		return err
	}
	if follow {
		<-ctx.Done()
	}
	return ctx.Err()
}

// Watch implements runtime.Containers.
func (c *Containers) Watch(ctx context.Context, changed func()) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.changed:
			changed()
		}
	}
}

// call runs one change with its planned outcome.
func (c *Containers) call(ctx context.Context, name, workload string, effect func() error) error {
	outcome := c.outcome(name)
	if err := c.enter(name, workload); err != nil {
		return err
	}
	defer c.leave(workload)
	if c.Before != nil {
		c.Before(name)
	}
	select {
	case <-time.After(outcome.Delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if outcome.Refuse {
		return fmt.Errorf("%w: planned failure", runtime.ErrRefused)
	}
	c.mutex.Lock()
	err := effect()
	c.mutex.Unlock()
	c.signal()
	if c.After != nil {
		c.After(name)
	}
	if err == nil && outcome.LoseReply {
		return errLost
	}
	return err
}

func (c *Containers) outcome(name string) Outcome {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.Plan == nil {
		return Outcome{}
	}
	return c.Plan(name)
}

func (c *Containers) enter(name, workload string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if name != "pull" {
		c.calls = append(c.calls, name)
	}
	if workload == "" {
		return nil
	}
	if c.inProgress[workload] {
		c.violate("%s of %s overlaps another call", name, workload)
	}
	c.inProgress[workload] = true
	return nil
}

func (c *Containers) leave(workload string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.inProgress, workload)
}

func (c *Containers) workload(id string) string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	target := c.instances[id]
	if target == nil {
		return ""
	}
	if target.foreign {
		c.violate("a call touched the foreign container %s", id)
	}
	return target.WorkloadID
}

func (c *Containers) drop(id string) {
	delete(c.names, c.instances[id].name)
	delete(c.instances, id)
}

func (c *Containers) violate(format string, values ...any) {
	c.violations = append(c.violations, fmt.Sprintf(format, values...))
}

func (c *Containers) signal() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.dropEvents {
		return
	}
	select {
	case c.changed <- struct{}{}:
	default:
	}
}
