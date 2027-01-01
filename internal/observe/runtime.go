// Package observe reads the state and the metrics of a host. Nothing in it can change a workload.
package observe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/takeover"
)

const (
	labelAuthority = takeover.LabelAuthority
	labelHelper    = "io.firekeeper.helper"
)

var errReadOnly = errors.New("this client only reads")

// Runtime reads one container runtime. Its type has no method that changes a container, and its
// connection refuses every request that is not a read.
type Runtime struct {
	name string
	// managed means that Firekeeper runs its own containers here too.
	managed bool
	// The interface hides the other methods of the client from this package.
	client reader
	close  func() error
}

type reader interface {
	ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error)
	ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	ContainerLogs(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error)
	Events(context.Context, client.EventsListOptions) client.EventsResult
}

// NewRuntime returns a reader for the socket, such as unix:///run/docker.sock. Managed says that the agent uses the same one.
func NewRuntime(socket string, managed bool) (*Runtime, error) {
	connection, err := client.New(client.WithHost(socket), client.WithHTTPRequestHook(refuseChanges))
	if err != nil {
		return nil, err
	}
	return &Runtime{name: strings.TrimPrefix(socket, "unix://"), managed: managed, client: connection, close: connection.Close}, nil
}

func refuseChanges(request *http.Request) error {
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		return fmt.Errorf("%w: %s %s", errReadOnly, request.Method, request.URL.Path)
	}
	return nil
}

// Close closes the idle connections.
func (r *Runtime) Close() error { return r.close() }

// found is a discovered workload with what the sampler needs.
type found struct {
	model.Discovered
	processID   int
	hostNetwork bool
	domainUUID  string
}

// list returns the containers that do not belong to the authority and that no workload took over.
func (r *Runtime) list(ctx context.Context, authority string, takenOver map[string]bool) ([]found, error) {
	list, err := r.client.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	var result []found
	for _, item := range list.Items {
		if item.Labels[labelAuthority] == authority || item.Labels[labelHelper] != "" || takenOver[item.ID] {
			continue
		}
		details, err := r.client.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})
		// Podman 4.9.3 answers 500 when the container disappears during the call.
		if errdefs.IsNotFound(err) || err != nil && strings.Contains(err.Error(), "no such container") {
			continue
		}
		if err != nil {
			return nil, err
		}
		result = append(result, r.describe(item, details.Container))
	}
	return result, nil
}

// logs copies the output of a container. A terminal has one stream, and other containers mark two.
func (r *Runtime) logs(ctx context.Context, name string, follow bool, tail int, stdout, stderr io.Writer) error {
	details, err := r.client.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	stream, err := r.client.ContainerLogs(ctx, name, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return err
	}
	defer stream.Close()
	if details.Container.Config != nil && details.Container.Config.Tty {
		_, err = io.Copy(stdout, stream)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, stream)
	}
	return err
}

func (r *Runtime) describe(item container.Summary, details container.InspectResponse) found {
	name := strings.TrimPrefix(details.Name, "/")
	result := found{Discovered: model.Discovered{
		Key: model.DiscoveryKey(r.name, name), Kind: model.DiscoveredContainer, Runtime: r.name, Name: name, Image: item.Image, RuntimeID: details.ID,
	}}
	if details.State != nil {
		result.State, result.RawState = observed(string(details.State.Status)), string(details.State.Status)
		result.processID = details.State.Pid
		if startedAt, err := time.Parse(time.RFC3339Nano, details.State.StartedAt); err == nil && startedAt.Year() > 1970 {
			result.StartedAt = startedAt.UTC()
		}
	}
	if details.Config != nil {
		project, service, dependencies, _ := takeover.Compose(details.Config.Labels)
		result.ComposeProject, result.ComposeService = project, service
		result.DependsOn = slices.Sorted(maps.Keys(dependencies))
		for _, variable := range details.Config.Env {
			name, _, _ := strings.Cut(variable, "=")
			result.EnvironmentNames = append(result.EnvironmentNames, name)
		}
		slices.Sort(result.EnvironmentNames)
	}
	if details.HostConfig != nil {
		result.RestartPolicy, result.MemoryLimitBytes = takeover.RestartPolicy(details), details.HostConfig.Memory
		result.hostNetwork = details.HostConfig.NetworkMode.IsHost()
	}
	if details.Config != nil && details.HostConfig != nil {
		result.TakeoverProblem = takeover.Problem(details)
	} else {
		result.TakeoverProblem = "the runtime did not report the container settings"
	}
	if !r.managed {
		result.TakeoverProblem = "it runs in another runtime than the one that the agent uses"
	}
	for _, mount := range details.Mounts {
		source := mount.Source
		if mount.Name != "" {
			source = mount.Name
		}
		text := source + ":" + mount.Destination
		if !mount.RW {
			text += ":ro"
		}
		result.Mounts = append(result.Mounts, text)
	}
	slices.Sort(result.Mounts)
	if details.NetworkSettings != nil {
		for port, bindings := range details.NetworkSettings.Ports {
			for _, binding := range bindings {
				address := "*" // Podman leaves the address empty for all interfaces
				if binding.HostIP.IsValid() {
					address = binding.HostIP.String()
				}
				result.Ports = append(result.Ports, fmt.Sprintf("%s:%s->%s", address, binding.HostPort, port))
			}
		}
		for network := range details.NetworkSettings.Networks {
			result.Networks = append(result.Networks, network)
		}
		slices.Sort(result.Ports)
		slices.Sort(result.Networks)
	}
	return result
}

func observed(state string) model.ObservedState {
	switch state {
	case "created", "configured", "initialized":
		return model.ObservedCreated
	case "running":
		return model.ObservedRunning
	case "paused":
		return model.ObservedPaused
	case "exited", "stopped":
		return model.ObservedStopped
	case "stopping", "removing", "restarting":
		return model.ObservedStopping
	}
	return model.ObservedOther
}

// watch calls changed after each container event, until the stream breaks.
func (r *Runtime) watch(ctx context.Context, changed func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := r.client.Events(ctx, client.EventsListOptions{Filters: client.Filters{}.Add("type", "container")})
	for {
		select {
		case message := <-events.Messages:
			// Health checks and `exec` create events all the time and change nothing here.
			if action := string(message.Action); !strings.HasPrefix(action, "exec") && !strings.HasPrefix(action, "health") {
				changed()
			}
		case err := <-events.Err:
			if err == nil {
				err = io.EOF
			}
			return err
		}
	}
}
