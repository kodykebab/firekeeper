package container

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
)

// TestExistingContainer controls a container that another tool created, with a terminal and a memory limit.
func TestExistingContainer(t *testing.T) {
	t.Parallel()
	driver, ctx := newDriver(t), t.Context()
	if _, err := driver.Pull(ctx, image); err != nil {
		t.Fatal(err)
	}
	created, err := driver.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: image, Cmd: []string{"sh", "-c", "trap 'exit 0' TERM; echo ready; while :; do sleep 0.1; done"}, Tty: true},
		// The default of Podman can be the journal, which a test host does not have.
		HostConfig: &container.HostConfig{LogConfig: container.LogConfig{Type: "json-file"}, Resources: container.Resources{Memory: 32 << 20}, RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyOnFailure, MaximumRetryCount: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.ID
	t.Cleanup(func() {
		driver.client.ContainerRemove(context.Background(), id, client.ContainerRemoveOptions{Force: true})
	})
	observe := func(state model.ObservedState, policy string) model.Instance {
		t.Helper()
		found := waitForExisting(t, driver, id, state)
		if found.RestartPolicy != policy || found.Problem != "" || found.MemoryBytes != 32<<20 {
			t.Errorf("found %+v, want the policy %s", found, policy)
		}
		return found
	}
	observe(model.ObservedCreated, "on-failure:3")
	if err := driver.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	running := observe(model.ObservedRunning, "on-failure:3")
	if err := driver.SetRestartPolicy(ctx, id, model.RestartNever); err != nil {
		if strings.Contains(err.Error(), "Podman can do since version 5") {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	if after := observe(model.ObservedRunning, model.RestartNever); !after.StartedAt.Equal(running.StartedAt) {
		t.Error("the new policy restarted the container")
	}
	var logs strings.Builder
	if err := driver.Logs(ctx, id, false, 10, &logs, &logs); err != nil || !strings.HasPrefix(logs.String(), "ready") {
		t.Errorf("logs: %q, %v", logs.String(), err)
	}
	if err := driver.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	observe(model.ObservedStopped, model.RestartNever)
	if err := driver.Delete(ctx, id); err == nil {
		t.Fatal("the container of another tool was deleted")
	}
	if err := driver.SetRestartPolicy(ctx, id, "on-failure:3"); err != nil {
		t.Fatal(err)
	}
	observe(model.ObservedStopped, "on-failure:3")
}

func waitForExisting(t *testing.T, driver *Driver, id string, state model.ObservedState) model.Instance {
	t.Helper()
	var last []model.Instance
	for range 100 {
		var err error
		if last, err = driver.List(t.Context(), []string{id}); err != nil {
			t.Fatal(err)
		}
		if len(last) == 1 && last[0].State == state {
			return last[0]
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the container did not become %s: %+v", state, last)
	return model.Instance{}
}
