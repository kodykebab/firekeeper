// Package takeover reads from a container of another tool whether Firekeeper can manage it. It changes nothing.
package takeover

import (
	"strconv"

	"github.com/moby/moby/api/types/container"

	"github.com/kodykebab/firekeeper/internal/model"
)

// LabelAuthority marks the containers that Firekeeper created.
const LabelAuthority = "io.firekeeper.authority"

// Labels of tools that start their containers themselves.
const (
	labelSystemdUnit  = "PODMAN_SYSTEMD_UNIT"
	labelSwarmService = "com.docker.swarm.service.name"
	labelKubernetes   = "io.kubernetes.pod.name"
)

// Problem returns why Firekeeper must not manage a container of another tool, or "".
func Problem(details container.InspectResponse) string {
	labels := details.Config.Labels
	switch {
	case labels[LabelAuthority] != "":
		return "Firekeeper created this container"
	case labels[labelSystemdUnit] != "":
		return "the systemd service " + labels[labelSystemdUnit] + " starts and stops it"
	case labels[labelSwarmService] != "" || labels[labelKubernetes] != "":
		return "a cluster of another tool starts and stops it"
	case details.HostConfig.AutoRemove:
		return "the runtime deletes it when it stops"
	}
	return ""
}

// RestartPolicy returns the restart policy as text, such as on-failure:3.
func RestartPolicy(details container.InspectResponse) string {
	policy := details.HostConfig.RestartPolicy
	switch {
	case policy.IsNone():
		return model.RestartNever
	case policy.IsOnFailure() && policy.MaximumRetryCount > 0:
		return string(policy.Name) + ":" + strconv.Itoa(policy.MaximumRetryCount)
	}
	return string(policy.Name)
}
