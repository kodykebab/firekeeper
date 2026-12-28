package container

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/takeover"
)

func existingInstance(details container.InspectResponse) model.Instance {
	result := instance(details)
	// The labels belong to the creator. The volumes stay with the container, because Firekeeper never replaces it.
	result.WorkloadID, result.Authority, result.Generation, result.Secrets, result.ImageVolumes = "", "", 0, nil, nil
	result.ImageDigest, result.MemoryBytes = details.Config.Image, details.HostConfig.Memory
	result.RestartPolicy, result.HostNetwork = takeover.RestartPolicy(details), details.HostConfig.NetworkMode.IsHost()
	result.Problem = takeover.Problem(details)
	return result
}

// SetRestartPolicy implements runtime.Containers.
func (d *Driver) SetRestartPolicy(ctx context.Context, id, policy string) error {
	name, retries, _ := strings.Cut(policy, ":")
	parsed := container.RestartPolicy{Name: container.RestartPolicyMode(name)}
	parsed.MaximumRetryCount, _ = strconv.Atoi(retries) // the intent is valid, and only on-failure has a number
	if _, err := d.client.ContainerUpdate(ctx, id, client.ContainerUpdateOptions{RestartPolicy: &parsed}); err != nil {
		return refused(fmt.Errorf("change the restart policy to %s, which Podman can do since version 5: %w", policy, err))
	}
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err == nil && takeover.RestartPolicy(details.Container) != policy {
		err = fmt.Errorf("%w: the runtime did not change the restart policy to %s", runtime.ErrRefused, policy)
	}
	return err
}
