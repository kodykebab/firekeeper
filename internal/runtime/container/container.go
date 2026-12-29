// Package container controls containers on Docker and Podman through the Docker Engine API.
package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/takeover"
)

const (
	labelAuthority  = takeover.LabelAuthority
	labelWorkload   = "io.firekeeper.workload"
	labelGeneration = "io.firekeeper.generation"
	labelName       = "io.firekeeper.name"
	labelImage      = "io.firekeeper.image"
	labelSecrets    = "io.firekeeper.secrets"
	labelIsolated   = "io.firekeeper.isolated"
	labelVolumes    = "io.firekeeper.volumes"
)

// Driver controls the containers of one authority on one runtime.
type Driver struct {
	client    *client.Client
	authority string
	// secretDirectory holds the secret files of the containers, in one directory for each.
	secretDirectory string
	// lanAddress returns the address for the ports with `bind: lan`.
	lanAddress func() (string, error)
	registry   runtime.Registry
	// existing holds the IDs of the last List that belong to other tools.
	existing atomic.Pointer[[]string]
	// networks keeps a network from being removed while a new container needs it.
	networks sync.Mutex
}

// Options describe the runtime and the host.
type Options struct {
	Socket          string // such as unix:///run/docker.sock
	Authority       string
	SecretDirectory string
	LANAddress      func() (string, error)
	Registry        runtime.Registry
}

// New returns a driver. It does not connect yet.
func New(options Options) (*Driver, error) {
	connection, err := client.New(client.WithHost(options.Socket), client.WithHTTPRequestHook(allowLoopbackRegistry))
	if err != nil {
		return nil, err
	}
	return &Driver{client: connection, authority: options.Authority, secretDirectory: options.SecretDirectory, lanAddress: options.LANAddress, registry: options.Registry}, nil
}

// Close closes the idle connections.
func (d *Driver) Close() error { return d.client.Close() }

// List implements runtime.Containers.
func (d *Driver) List(ctx context.Context, existing []string) ([]model.Instance, error) {
	d.existing.Store(&existing)
	// Podman 4.9.3 finds nothing for a label filter without a value.
	filters := client.Filters{}.Add("label", labelAuthority+"="+d.authority)
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return nil, err
	}
	ids := slices.Clone(existing)
	for _, item := range list.Items {
		if !slices.Contains(existing, item.ID) {
			ids = append(ids, item.ID)
		}
	}
	var instances []model.Instance
	for _, id := range ids {
		result, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		// Podman 4.9.3 answers 500 when the container disappears during the call.
		if errdefs.IsNotFound(err) || err != nil && strings.Contains(err.Error(), "no such container") {
			continue
		}
		if err != nil {
			return nil, err
		}
		found := instance(result.Container)
		if slices.Contains(existing, id) {
			found = existingInstance(result.Container)
		}
		instances = append(instances, found)
	}
	return instances, nil
}

func instance(details container.InspectResponse) model.Instance {
	labels := details.Config.Labels
	generation, _ := strconv.ParseUint(labels[labelGeneration], 10, 64)
	var secrets map[string]uint64
	if text := labels[labelSecrets]; text != "" {
		json.Unmarshal([]byte(text), &secrets) // a damaged label only hides the versions
	}
	var volumes, declared []string
	if text := labels[labelVolumes]; text != "" {
		json.Unmarshal([]byte(text), &declared) // a damaged label only causes a warning
	}
	for _, mounted := range details.Mounts {
		if mounted.Type == mount.TypeVolume && !slices.Contains(declared, mounted.Destination) {
			volumes = append(volumes, mounted.Destination)
		}
	}
	slices.Sort(volumes)
	return model.Instance{
		ImageVolumes: volumes,
		Health:       health(details.State.Health), Secrets: secrets,
		RuntimeID: details.ID, WorkloadID: labels[labelWorkload], Authority: labels[labelAuthority], Generation: generation,
		State: observed(string(details.State.Status)), RawState: string(details.State.Status), Reason: details.State.Error,
		ExitCode: details.State.ExitCode, ProcessID: details.State.Pid, StartedAt: runTime(details.State.StartedAt), FinishedAt: runTime(details.State.FinishedAt), ImageDigest: labels[labelImage],
	}
}

// runTime returns zero for something that did not happen yet.
func runTime(text string) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, text)
	if at.Year() < 1971 {
		return time.Time{}
	}
	return at
}

func health(state *container.Health) model.Health {
	if state == nil {
		return model.HealthUnknown
	}
	switch state.Status {
	case container.Healthy:
		return model.HealthHealthy
	case container.Unhealthy:
		return model.HealthUnhealthy
	}
	return model.HealthUnknown
}

func observed(state string) model.ObservedState {
	switch state {
	case "created", "configured", "initialized":
		return model.ObservedCreated
	case "running":
		return model.ObservedRunning
	case "paused":
		return model.ObservedPaused
	case "exited":
		return model.ObservedStopped
	case "stopping", "stopped", "removing", "restarting":
		// Podman reports "stopped" until it has cleaned up. The state "exited" follows.
		return model.ObservedStopping
	}
	return model.ObservedOther
}

// Pull implements runtime.Containers.
func (d *Driver) Pull(ctx context.Context, image string) (string, error) {
	if path, built := model.BuiltImagePath(image); built {
		image = d.registry.Address + "/" + path
	}
	if d.isBuilt(image) {
		return image, unavailable(d.pullBuilt(ctx, image))
	}
	if d.hasExact(ctx, image) {
		return image, nil
	}
	response, err := d.client.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return "", unavailable(refused(err))
	}
	defer response.Close()
	if err := response.Wait(ctx); err != nil {
		return "", unavailable(err)
	}
	details, err := d.client.ImageInspect(ctx, image)
	if err != nil {
		return "", err
	}
	return digest(image, details.RepoDigests)
}

// finalAnswers are the words of registries and runtimes for a wrong name, a missing right or the wrong processor. Most of
// these errors reach the client only as text.
var finalAnswers = []string{"not found", "manifest unknown", "name unknown", "unauthorized", "denied", "forbidden", "no matching manifest", "no image found", "invalid reference"}

// unavailable marks the error of a pull, unless the registry gave a final answer.
func unavailable(err error) error {
	if err == nil || errors.Is(err, runtime.ErrRefused) {
		return err
	}
	text := strings.ToLower(err.Error())
	if slices.ContainsFunc(finalAnswers, func(answer string) bool { return strings.Contains(text, answer) }) {
		return err
	}
	return fmt.Errorf("%w: %w", runtime.ErrImageUnavailable, err)
}

// hasExact reports whether the host already has the image with this digest. No registry can have a newer one.
func (d *Driver) hasExact(ctx context.Context, image string) bool {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return false
	}
	if _, exact := named.(reference.Digested); !exact {
		return false
	}
	_, err = d.client.ImageInspect(ctx, image)
	return err == nil
}

// digest selects the digest that belongs to the repository of the image.
func digest(image string, digests []string) (string, error) {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", err
	}
	if _, exact := named.(reference.Digested); exact {
		return image, nil
	}
	for _, candidate := range digests {
		other, err := reference.ParseNormalizedNamed(candidate)
		if err == nil && other.Name() == named.Name() {
			return other.String(), nil
		}
	}
	return "", fmt.Errorf("the runtime reports no digest for %s", image)
}

// Start implements runtime.Containers.
func (d *Driver) Start(ctx context.Context, id string) error {
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	if err := d.joinStack(ctx, details.Container); err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	if details.Container.Config.Labels[labelIsolated] != "" {
		if err := d.isolate(ctx, id); err != nil {
			return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
		}
	}
	_, err = d.client.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return refused(err)
}

// Stop implements runtime.Containers.
func (d *Driver) Stop(ctx context.Context, id string) error {
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	signal := details.Container.Config.StopSignal
	if signal == "" {
		// The API reads an empty signal as SIGKILL.
		signal = "SIGTERM"
	}
	return d.signal(ctx, id, signal)
}

// Kill implements runtime.Containers.
func (d *Driver) Kill(ctx context.Context, id string) error { return d.signal(ctx, id, "SIGKILL") }

func (d *Driver) signal(ctx context.Context, id, signal string) error {
	_, err := d.client.ContainerKill(ctx, id, client.ContainerKillOptions{Signal: signal})
	return refused(err)
}

// Freeze implements runtime.Containers.
func (d *Driver) Freeze(ctx context.Context, id string) error {
	_, err := d.client.ContainerPause(ctx, id, client.ContainerPauseOptions{})
	// Another tool paused it first. Podman reports this as an internal error.
	if err != nil && strings.Contains(err.Error(), "already paused") {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	return refused(err)
}

// Thaw implements runtime.Containers.
func (d *Driver) Thaw(ctx context.Context, id string) error {
	if _, err := d.client.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{}); err != nil {
		return refused(err)
	}
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	return d.joinStack(ctx, details.Container)
}

// Delete implements runtime.Containers. Anonymous volumes of the image stay, because they are data.
func (d *Driver) Delete(ctx context.Context, id string) error {
	d.networks.Lock()
	defer d.networks.Unlock()
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	if !d.created(details.Container) {
		return fmt.Errorf("%w: another tool created the container", runtime.ErrRefused)
	}
	if _, err := d.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{}); err != nil {
		return refused(err)
	}
	if image := details.Container.Config.Labels[labelImage]; d.isBuilt(image) {
		// The registry still has the image. A tag means that its layers wait for the next build.
		if built, err := d.client.ImageInspect(ctx, image); err == nil && !slices.ContainsFunc(built.RepoTags, d.isBuildTag) {
			d.removeBuilt(ctx, image)
		}
	}
	stack, _, _ := strings.Cut(details.Container.Config.Labels[labelName], "/")
	return errors.Join(
		os.RemoveAll(filepath.Join(d.secretDirectory, strings.TrimPrefix(details.Container.Name, "/"))),
		d.removeNetworks(ctx, stack),
	)
}

// created reports whether Firekeeper created the container.
func (d *Driver) created(details container.InspectResponse) bool {
	return details.Config.Labels[labelAuthority] == d.authority
}

// Watch implements runtime.Containers. It also keeps the firewall rules for the isolated containers.
func (d *Driver) Watch(ctx context.Context, changed func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream := d.client.Events(ctx, client.EventsListOptions{
		// Another tool gave an existing container no label of Firekeeper.
		Filters: client.Filters{}.Add("type", "container"),
	})
	firewall := time.NewTicker(firewallInterval)
	defer firewall.Stop()
	for {
		select {
		case <-firewall.C:
			if err := d.keepFirewall(ctx); err != nil {
				return fmt.Errorf("keep the isolated containers away from the local network: %w", err)
			}
		case message := <-stream.Messages:
			if d.concerns(message) {
				changed()
			}
		case err := <-stream.Err:
			if err == nil {
				err = io.EOF
			}
			return err
		}
	}
}

func (d *Driver) concerns(message events.Message) bool {
	if message.Actor.Attributes[labelAuthority] == d.authority {
		return true
	}
	// Each health check of a container creates events and changes nothing here.
	action, existing := string(message.Action), d.existing.Load()
	return existing != nil && slices.Contains(*existing, message.Actor.ID) && !strings.HasPrefix(action, "exec")
}

// request sends a call that the client library does not have, or whose answer it cannot read.
func (d *Driver) request(ctx context.Context, method, path string, header http.Header) (*http.Response, error) {
	dial := d.client.Dialer()
	connection := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
	}}
	request, err := http.NewRequestWithContext(ctx, method, "http://runtime"+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header = header
	return connection.Do(request)
}

// refused marks the errors of a call that the runtime rejected before it did anything.
func refused(err error) error {
	switch {
	case err == nil:
		return nil
	case errdefs.IsNotFound(err), errdefs.IsConflict(err), errdefs.IsInvalidArgument(err), errdefs.IsPermissionDenied(err):
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	return err
}
