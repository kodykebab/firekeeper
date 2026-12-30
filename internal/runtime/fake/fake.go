// Package fake holds a container runtime and a libvirt in memory. They can fail, delay, lose replies and change
// state on their own. They record every violation of the safety rules.
package fake

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// Containers implements runtime.Containers.
type Containers struct {
	recorder
	next      int
	instances map[string]*instance
	names     map[string]string
	images    map[string]bool
	services  map[string]func(net.Conn)
	broken    []string
	volumes   []string
	hangups   atomic.Int32
	// copies holds the volumes of each copy by its workload.
	copies       map[string][]model.Volume
	brokenCopies map[string]int // starts that fail
	// testDatabases are the copies that started for tests since TakeTestDatabases.
	testDatabases []runtime.CreateRequest
	links         []runtime.Link
	// runtimeVolumes holds the directories of the volumes that another tool created, by name.
	runtimeVolumes map[string]string
	settings       map[string]model.ContainerSettings

	// IgnoreStop makes containers of these workloads ignore the stop signal.
	IgnoreStop map[string]bool
	// AllowKill holds the workloads for which a forced stop was requested.
	AllowKill map[string]bool
}

type instance struct {
	model.Instance
	name        string
	environment map[string]string
	// exclusive marks a container that must never run next to another one of its workload.
	exclusive bool
	// foreign marks a container that Firekeeper must never touch.
	foreign bool
	// existing marks a container that another tool created and Firekeeper can take over.
	existing bool
	// pausedOutside marks a pause that Firekeeper must not end.
	pausedOutside bool
	// contested marks a pause during a call of Firekeeper. After a lost reply, nobody can tell whose pause it is.
	contested bool
	// connections end with the process.
	connections []net.Conn
}

// exit ends the process of the container.
func (i *instance) exit() {
	i.State, i.RawState, i.FinishedAt = model.ObservedStopped, "exited", time.Now()
	for _, connection := range i.connections {
		connection.Close()
	}
	i.connections = nil
}

// New returns an empty runtime.
func New() *Containers {
	return &Containers{
		instances: map[string]*instance{}, names: map[string]string{},
		images: map[string]bool{}, services: map[string]func(net.Conn){},
		copies: map[string][]model.Volume{}, brokenCopies: map[string]int{},
		runtimeVolumes: map[string]string{}, settings: map[string]model.ContainerSettings{},
		recorder: newRecorder(), IgnoreStop: map[string]bool{}, AllowKill: map[string]bool{},
	}
}

// List implements runtime.Containers.
func (c *Containers) List(ctx context.Context, existing []string) ([]model.Instance, error) {
	if outcome := c.outcome("list"); outcome.Refuse {
		return nil, runtime.ErrRefused
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	// The agent ignores what a list shows of a workload while a call for it runs.
	maps.DeleteFunc(c.unseen, func(workload string, lost time.Time) bool {
		return !c.inProgress[workload] && time.Now().After(lost)
	})
	var result []model.Instance
	for id, instance := range c.instances {
		if !instance.existing || slices.Contains(existing, id) {
			result = append(result, instance.Instance)
		}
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
		c.instances[id] = &instance{name: name, environment: request.Environment, exclusive: request.Intent.Exclusive(), Instance: model.Instance{
			RuntimeID: id, WorkloadID: workload, Authority: request.Authority, Generation: request.Intent.InstanceGeneration(),
			State: model.ObservedCreated, RawState: "created", ImageDigest: request.Image, Secrets: request.Secrets,
			ImageVolumes: c.volumes,
		}}
		return nil
	})
	return id, err
}

// Start implements runtime.Containers.
func (c *Containers) Start(ctx context.Context, id string) error {
	if strings.HasPrefix(id, copyPrefix) {
		return c.restartCopy(ctx, id)
	}
	return c.call(ctx, "start", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil {
			return errors.New("no such container")
		}
		running := 0
		for _, other := range c.instances {
			if other.WorkloadID == target.WorkloadID && other != target && !other.foreign && other.State == model.ObservedRunning {
				running++
			}
		}
		if running > 1 || running == 1 && target.exclusive {
			c.violate("%s started while %d containers of the same workload run", id, running)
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
			target.exit()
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
		target.exit()
		target.ExitCode = 137
		return nil
	})
}

// Freeze implements runtime.Containers.
func (c *Containers) Freeze(ctx context.Context, id string) error {
	return c.call(ctx, "freeze", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil || target.State != model.ObservedRunning {
			return fmt.Errorf("%w: the container does not run", runtime.ErrRefused)
		}
		target.State, target.RawState = model.ObservedPaused, "paused"
		return nil
	})
}

// Thaw implements runtime.Containers.
func (c *Containers) Thaw(ctx context.Context, id string) error {
	return c.call(ctx, "thaw", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil || target.State != model.ObservedPaused {
			return errors.New("the container is not paused")
		}
		if target.pausedOutside && !target.contested {
			c.violate("%s was paused by another tool, and Firekeeper resumed it", id)
		}
		target.State, target.RawState = model.ObservedRunning, "running"
		return nil
	})
}

// SetRestartPolicy implements runtime.Containers.
func (c *Containers) SetRestartPolicy(ctx context.Context, id, policy string) error {
	return c.call(ctx, "set-restart-policy", c.workload(id), func() error {
		target := c.instances[id]
		if target == nil || !target.existing {
			return fmt.Errorf("%w: no such container of another tool", runtime.ErrRefused)
		}
		target.RestartPolicy = policy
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
		if target.existing {
			c.violate("%s was deleted, and another tool created it", id)
		}
		c.drop(id)
		return nil
	})
}

// Build implements runtime.Containers. The image depends only on the archive. An archive that starts with "broken" fails.
func (c *Containers) Build(ctx context.Context, request runtime.BuildRequest) (string, error) {
	content, err := io.ReadAll(request.Archive)
	if err != nil {
		return "", err
	}
	if request.Buildpacks {
		request.Dockerfile = fmt.Sprint("buildpacks ", request.Environment)
	}
	fmt.Fprintf(request.Log, "building %s for %s with %d MiB\n", request.Dockerfile, request.WorkloadID, request.MemoryBytes>>20)
	var digest string
	err = c.call(ctx, "build", "", func() error {
		if strings.HasPrefix(string(content), "broken") {
			return errors.New("the build failed")
		}
		digest = fmt.Sprintf("sha256:%x", sha256.Sum256(content))
		return nil
	})
	return digest, err
}

// Test implements runtime.Containers. The command "false" fails.
func (c *Containers) Test(ctx context.Context, request runtime.TestRequest) error {
	content, err := io.ReadAll(request.Archive)
	if err != nil {
		return err
	}
	fmt.Fprintf(request.Log, "testing %d bytes in %s with %v and %d MiB\n", len(content), request.Image, request.Environment, request.MemoryBytes>>20)
	if request.Prepare != nil {
		defer c.removeTestDatabases()
		if err := request.Prepare(ctx); err != nil {
			return err
		}
	}
	return c.call(ctx, "test", "", func() error {
		for _, command := range request.Commands {
			fmt.Fprintln(request.Log, "$", command)
			if command == "false" {
				return fmt.Errorf("the test %q failed with exit code 1", command)
			}
		}
		return nil
	})
}

// RemoveHelpers implements runtime.Containers. A helper leaves nothing here.
func (c *Containers) RemoveHelpers(context.Context) error { return nil }

// CleanSecrets implements runtime.Containers. The secrets are only in memory here.
func (c *Containers) CleanSecrets(context.Context) error { return nil }

// CleanBuilds implements runtime.Containers. A build leaves nothing here.
func (c *Containers) CleanBuilds(context.Context) error { return nil }

// HasVolume implements runtime.Containers.
func (c *Containers) HasVolume(_ context.Context, name string) (bool, error) {
	return c.volumeDirectory(name) != "", nil
}

// Settings implements runtime.Containers.
func (c *Containers) Settings(_ context.Context, id string) (model.ContainerSettings, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	settings, found := c.settings[id]
	if !found {
		return settings, fmt.Errorf("%w: no such container of another tool", runtime.ErrRefused)
	}
	return settings, nil
}

func (c *Containers) volumeDirectory(name string) string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.runtimeVolumes[name]
}

// Dial implements runtime.Containers. The service of the workload answers.
func (c *Containers) Dial(ctx context.Context, id string, _ uint16) (net.Conn, error) {
	// A container can stop between the choice of the caller and the connection.
	time.Sleep(5 * time.Millisecond)
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if workload, isCopy := strings.CutPrefix(id, copyPrefix); isCopy {
		service := c.services[workload]
		if service == nil && slices.ContainsFunc(c.testDatabases, func(database runtime.CreateRequest) bool { return database.Intent.WorkloadID == workload }) {
			service = func(connection net.Conn) { connection.Close() }
		}
		if _, exists := c.copies[workload]; !exists || c.brokenCopies[workload] > 0 || service == nil {
			return nil, errors.New("connection refused")
		}
		client, server := net.Pipe()
		go service(server)
		return client, nil
	}
	target := c.instances[id]
	if target == nil || target.State != model.ObservedRunning || c.services[target.WorkloadID] == nil || slices.Contains(c.broken, target.ImageDigest) {
		return nil, errors.New("connection refused")
	}
	client, server := net.Pipe()
	target.connections = append(target.connections, server)
	go c.services[target.WorkloadID](server)
	return client, nil
}

// Exec implements runtime.Containers. It knows the commands "exit 3", "size", which prints each size of the terminal,
// and "cat". A command that lost its user counts as a hangup.
func (c *Containers) Exec(ctx context.Context, id string, request runtime.ExecRequest) (int, error) {
	c.mutex.Lock()
	target := c.instances[id]
	runs := target != nil && target.State == model.ObservedRunning
	c.mutex.Unlock()
	if !runs {
		return 0, errors.New("the container does not run")
	}
	ended := make(chan error, 1)
	command := strings.Join(request.Command, " ")
	if request.Terminal && request.Command[0] == "sh" {
		command = "cat" // the shell that a terminal starts
	}
	switch command {
	case "exit 3":
		fmt.Fprint(request.ErrorOutput, "wrong")
		return 3, nil
	case "dump":
		_, err := io.WriteString(request.Output, "a dump")
		return 0, err
	case "size":
		size := <-request.Sizes
		fmt.Fprintf(request.Output, "%d x %d", size.Rows, size.Columns)
		return 0, nil
	case "cat":
		go func() {
			_, err := io.Copy(request.Output, request.Input)
			ended <- err
		}()
	default:
		return 127, nil
	}
	select {
	case err := <-ended:
		if ctx.Err() == nil {
			return 0, err
		}
	case <-ctx.Done():
	}
	c.hangups.Add(1)
	return 0, ctx.Err()
}

// Hangups returns how many commands lost their user.
func (c *Containers) Hangups() int { return int(c.hangups.Load()) }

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
