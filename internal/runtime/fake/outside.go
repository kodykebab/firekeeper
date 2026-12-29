package fake

import (
	"bufio"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Crash ends the running container of a workload, as a fault would.
func (c *Containers) Crash(workload string) {
	c.change(workload, model.ObservedRunning, func(target *instance) {
		target.State, target.RawState, target.ExitCode = model.ObservedStopped, "exited", 1
	})
}

// End ends the running container of a workload, as its own process would.
func (c *Containers) End(workload string, exitCode int) {
	c.change(workload, model.ObservedRunning, func(target *instance) {
		target.exit()
		target.ExitCode = exitCode
	})
}

// Pause pauses the running container of a workload, as another tool would.
func (c *Containers) Pause(workload string) {
	c.change(workload, model.ObservedRunning, func(target *instance) {
		target.State, target.RawState, target.pausedOutside = model.ObservedPaused, "paused", true
		_, unseen := c.unseen[workload]
		target.contested = c.inProgress[workload] || unseen
	})
}

// Unpause resumes every container of a workload that Pause stopped.
func (c *Containers) Unpause(workload string) {
	c.mutex.Lock()
	for _, target := range c.instances {
		if target.WorkloadID == workload && target.pausedOutside && target.State == model.ObservedPaused {
			target.State, target.RawState, target.pausedOutside = model.ObservedRunning, "running", false
		}
	}
	c.mutex.Unlock()
	c.signal()
}

// Vanish deletes a stopped container of a workload, as another tool would.
func (c *Containers) Vanish(workload string) {
	c.change(workload, model.ObservedStopped, func(target *instance) { c.drop(target.RuntimeID) })
}

// Add puts a container into the runtime that Firekeeper did not create.
func (c *Containers) Add(container model.Instance) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.instances[container.RuntimeID] = &instance{Instance: container, name: container.RuntimeID, foreign: true}
	c.names[container.RuntimeID] = container.RuntimeID
}

// AddExisting puts a container into the runtime that another tool created and that Firekeeper can take over.
func (c *Containers) AddExisting(container model.Instance) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.instances[container.RuntimeID] = &instance{Instance: container, name: container.RuntimeID, existing: true}
	c.names[container.RuntimeID] = container.RuntimeID
}

// Revive starts a stopped container that another tool created, as that tool would.
func (c *Containers) Revive(id string) {
	c.mutex.Lock()
	target := c.instances[id]
	target.State, target.RawState, target.StartedAt = model.ObservedRunning, "running", time.Now()
	c.mutex.Unlock()
	c.signal()
}

// Halt stops a container that another tool created, as that tool would.
func (c *Containers) Halt(id string) {
	c.mutex.Lock()
	c.instances[id].exit()
	c.mutex.Unlock()
	c.signal()
}

// SetSettings says how another tool configured a container.
func (c *Containers) SetSettings(settings model.ContainerSettings) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.settings[settings.ID] = settings
}

// AddVolume adds a volume that another tool created.
func (c *Containers) AddVolume(name, directory string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.runtimeVolumes[name] = directory
}

func (c *Containers) change(workload string, from model.ObservedState, apply func(*instance)) {
	c.mutex.Lock()
	for _, target := range c.instances {
		if target.WorkloadID == workload && target.State == from && !target.foreign {
			apply(target)
			break
		}
	}
	c.mutex.Unlock()
	c.signal()
}

// Of returns the containers that Firekeeper made for a workload, the newest generation first.
func (c *Containers) Of(workload string) []model.Instance {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var result []model.Instance
	for _, target := range c.instances {
		if target.WorkloadID == workload && !target.foreign {
			result = append(result, target.Instance)
		}
	}
	slices.SortFunc(result, func(a, b model.Instance) int { return int(b.Generation) - int(a.Generation) })
	return result
}

// Uptime returns how long the running container of a workload has run.
func (c *Containers) Uptime(workload string) time.Duration {
	for _, target := range c.Of(workload) {
		if target.State == model.ObservedRunning {
			return time.Since(target.StartedAt)
		}
	}
	return 0
}

// Break makes the containers of an image refuse every connection.
func (c *Containers) Break(image string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.broken = append(c.broken, image+"@sha256:fake")
}

// Serve sets what answers connections to the workload. Nil refuses them.
func (c *Containers) Serve(workload string, service func(net.Conn)) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.services[workload] = service
}

// ServeHTTP answers each request to the workload with one status.
func (c *Containers) ServeHTTP(workload string, status int) {
	c.Serve(workload, func(connection net.Conn) {
		defer connection.Close()
		if _, err := http.ReadRequest(bufio.NewReader(connection)); err == nil {
			fmt.Fprintf(connection, "HTTP/1.1 %d Status\r\nContent-Length: 0\r\n\r\n", status)
		}
	})
}

// SetImageVolumes names the paths that every image keeps in volumes of its own.
func (c *Containers) SetImageVolumes(paths ...string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.volumes = paths
}

// PruneImages deletes all images from the host.
func (c *Containers) PruneImages() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	clear(c.images)
}

// SetIgnoreStop makes the container of a workload ignore the stop signal.
func (c *Containers) SetIgnoreStop(workload string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.IgnoreStop[workload] = true
}

// AllowForce notes that the user asked for a forced stop.
func (c *Containers) AllowForce(workload string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.AllowKill[workload] = true
}

// Environment returns the environment of the running container.
func (c *Containers) Environment(workload string) map[string]string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, target := range c.instances {
		if target.WorkloadID == workload && target.State == model.ObservedRunning {
			return target.environment
		}
	}
	return nil
}

// BreakCopies makes the next starts of a copy of a workload end with status 1.
func (c *Containers) BreakCopies(workload string, starts int) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.brokenCopies[workload] = starts
}

// Copies returns the copies that exist, with the directories of their volumes.
func (c *Containers) Copies() map[string][]model.Volume {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return maps.Clone(c.copies)
}
