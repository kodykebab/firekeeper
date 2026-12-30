package fake

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const copyPrefix = "copy-"

// StartCopy implements runtime.Containers.
func (c *Containers) StartCopy(ctx context.Context, request runtime.CreateRequest) (string, error) {
	workload := request.Intent.WorkloadID
	return copyPrefix + workload, c.call(ctx, "copy", "", func() error {
		if !c.images[request.Image] {
			return runtime.ErrImageMissing
		}
		if _, exists := c.copies[workload]; exists {
			return errors.New("the name of the copy is in use")
		}
		c.copies[workload] = request.Intent.Volumes
		return nil
	})
}

func (c *Containers) restartCopy(ctx context.Context, id string) error {
	return c.call(ctx, "start copy", "", func() error {
		workload := strings.TrimPrefix(id, copyPrefix)
		if _, exists := c.copies[workload]; !exists {
			return errors.New("no such copy")
		}
		c.brokenCopies[workload]--
		return nil
	})
}

// Copy implements runtime.Containers.
func (c *Containers) Copy(_ context.Context, id string) (model.Instance, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	workload := strings.TrimPrefix(id, copyPrefix)
	if _, exists := c.copies[workload]; !exists {
		return model.Instance{}, errors.New("no such copy")
	}
	if c.brokenCopies[workload] > 0 {
		return model.Instance{RuntimeID: id, State: model.ObservedStopped, ExitCode: 1}, nil
	}
	return model.Instance{RuntimeID: id, State: model.ObservedRunning, StartedAt: time.Now(), Health: model.HealthHealthy}, nil
}

// RemoveCopies implements runtime.Containers.
func (c *Containers) RemoveCopies(context.Context) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	clear(c.copies)
	return nil
}

// StartTestDatabase implements runtime.Containers.
func (c *Containers) StartTestDatabase(ctx context.Context, request runtime.CreateRequest) (string, error) {
	id, err := c.StartCopy(ctx, request)
	if err == nil {
		c.mutex.Lock()
		defer c.mutex.Unlock()
		c.testDatabases = append(c.testDatabases, request)
	}
	return id, err
}

func (c *Containers) removeTestDatabases() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, database := range c.testDatabases {
		delete(c.copies, database.Intent.WorkloadID)
	}
}

// TakeTestDatabases returns the databases that started for tests since the last call.
func (c *Containers) TakeTestDatabases() []runtime.CreateRequest {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	taken := c.testDatabases
	c.testDatabases = nil
	return taken
}
