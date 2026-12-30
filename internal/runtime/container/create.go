package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// Create implements runtime.Containers.
func (d *Driver) Create(ctx context.Context, request runtime.CreateRequest) (string, error) {
	secrets, err := json.Marshal(request.Secrets)
	if err != nil {
		return "", err
	}
	options, err := d.options(runtime.ContainerName(request.Intent), request)
	if err != nil {
		return "", fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	options.Config.Labels = map[string]string{
		labelAuthority: request.Authority, labelWorkload: request.Intent.WorkloadID,
		labelGeneration: strconv.FormatUint(request.Intent.InstanceGeneration(), 10),
		labelName:       request.Intent.Stack + "/" + request.Intent.Name,
		// Podman reports the tag of the image instead of its digest.
		labelImage: request.Image, labelSecrets: string(secrets), labelVolumes: volumeLabel(request.Intent),
	}
	d.networks.Lock()
	defer d.networks.Unlock()
	if request.Intent.Isolated() {
		name := isolatedNetwork(request.Intent.Stack)
		options.Config.Labels[labelIsolated], options.HostConfig.NetworkMode = "true", container.NetworkMode(name)
		if err := d.ensureNetwork(ctx, name, false); err != nil {
			return "", fmt.Errorf("%w: %w", runtime.ErrRefused, err)
		}
	}
	result, err := d.client.ContainerCreate(ctx, options)
	if errdefs.IsNotFound(err) {
		return "", fmt.Errorf("%w: %w", runtime.ErrImageMissing, err)
	}
	return result.ID, refused(err)
}

// options returns the settings of the container, except its labels.
func (d *Driver) options(name string, request runtime.CreateRequest) (options client.ContainerCreateOptions, err error) {
	configuration := request.Intent.Container
	mounts, err := d.mounts(name, request)
	if err != nil {
		return options, err
	}
	ports, exposed, err := d.ports(configuration.Ports)
	if err != nil {
		return options, err
	}
	return client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image: request.Image, Entrypoint: configuration.Command, Cmd: configuration.Arguments, User: configuration.User,
			Env: environment(request.Environment), ExposedPorts: exposed, Healthcheck: healthCheck(request.Intent.Health),
		},
		HostConfig: &container.HostConfig{
			Mounts: mounts, PortBindings: ports, Init: &configuration.Init,
			// The default of rootless Podman is a network that the container cannot leave for the one of its stack.
			NetworkMode:   "bridge",
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			// The default of Docker has no size limit. The default of Podman can be the system journal, and
			// a rootless Podman that may not read the journal returns an empty log without an error.
			LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "2"}},
			Resources: container.Resources{
				// Equal limits switch swap off.
				Memory: configuration.MemoryBytes, MemorySwap: configuration.MemoryBytes,
				NanoCPUs: int64(configuration.CPUs * 1e9),
			},
		},
	}, nil
}

func environment(values map[string]string) []string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(values)) {
		list = append(list, name+"="+values[name])
	}
	return list
}

// healthCheck switches the check of the image off, unless the manifest asks for it.
func healthCheck(check *model.HealthCheck) *container.HealthConfig {
	if check != nil && check.Kind == model.HealthRuntime {
		return nil
	}
	return &container.HealthConfig{Test: []string{"NONE"}}
}

// mounts writes the secret files and returns all mounts.
func (d *Driver) mounts(name string, request runtime.CreateRequest) ([]mount.Mount, error) {
	var mounts []mount.Mount
	for _, wanted := range request.Intent.Container.Mounts {
		result := mount.Mount{Type: mount.TypeBind, Target: wanted.Path, ReadOnly: wanted.ReadOnly}
		if wanted.Secret != "" {
			source, err := d.writeSecret(name, wanted, request.SecretFiles[wanted.Path])
			if err != nil {
				return nil, err
			}
			result.Source, result.ReadOnly = source, true
		} else {
			index := slices.IndexFunc(request.Intent.Volumes, func(volume model.Volume) bool { return volume.Name == wanted.Volume })
			if index < 0 {
				return nil, fmt.Errorf("the volume %s is not declared", wanted.Volume)
			}
			volume := request.Intent.Volumes[index]
			if volume.Existing != "" {
				mounts = append(mounts, runtimeVolume(volume.Existing, wanted.Path, wanted.ReadOnly))
				continue
			}
			result.Source = volume.Directory
			// Docker refuses a missing source. Podman creates it, maybe on the wrong filesystem.
			if _, err := os.Stat(result.Source); err != nil {
				return nil, err
			}
		}
		mounts = append(mounts, result)
	}
	return mounts, nil
}

// runtimeVolume mounts by name and not by directory. The runtime then knows that the volume is in use, so a cleanup of
// unused volumes leaves its data alone.
func runtimeVolume(name, path string, readOnly bool) mount.Mount {
	return mount.Mount{Type: mount.TypeVolume, Source: name, Target: path, ReadOnly: readOnly, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}
}

// HasVolume implements runtime.Containers.
func (d *Driver) HasVolume(ctx context.Context, name string) (bool, error) {
	_, err := d.client.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// volumeLabel names the paths with a volume that the manifest declares, so that nobody takes them for one of the image.
func volumeLabel(intent model.Intent) string {
	var paths []string
	for _, wanted := range intent.Container.Mounts {
		if slices.ContainsFunc(intent.Volumes, func(volume model.Volume) bool { return volume.Name == wanted.Volume && volume.Existing != "" }) {
			paths = append(paths, wanted.Path)
		}
	}
	content, _ := json.Marshal(paths) // text always has a form in JSON
	return string(content)
}

// writeSecret saves a secret below a directory that only the agent can open. The file itself is
// readable, because the user inside the container is not the user of the agent.
func (d *Driver) writeSecret(container string, wanted model.Mount, content []byte) (string, error) {
	directory := filepath.Join(d.secretDirectory, container)
	if err := os.MkdirAll(d.secretDirectory, 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(directory, wanted.Secret)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// CleanSecrets implements runtime.Containers. The labels give the names, because a user can rename a container.
func (d *Driver) CleanSecrets(ctx context.Context) error {
	filters := client.Filters{}.Add("label", labelAuthority+"="+d.authority)
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return err
	}
	needed := map[string]bool{}
	for _, item := range list.Items {
		stack, name, _ := strings.Cut(item.Labels[labelName], "/")
		needed["fk-"+stack+"."+name+"-"+item.Labels[labelGeneration]] = true
	}
	return d.deleteSecrets(func(container string) bool {
		return needed[container] || strings.HasSuffix(container, copySuffix) || strings.HasPrefix(container, d.testName())
	})
}

func (d *Driver) deleteSecrets(isNeeded func(container string) bool) error {
	directories, err := os.ReadDir(d.secretDirectory)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, directory := range directories {
		if isNeeded(directory.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(d.secretDirectory, directory.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (d *Driver) ports(ports []model.Port) (network.PortMap, network.PortSet, error) {
	bindings, exposed := network.PortMap{}, network.PortSet{}
	for _, port := range ports {
		address := "127.0.0.1"
		if port.LAN {
			var err error
			if address, err = d.lanAddress(); err != nil {
				return nil, nil, err
			}
		}
		host, err := netip.ParseAddr(address)
		if err != nil {
			return nil, nil, err
		}
		inside, valid := network.PortFrom(port.Container, network.IPProtocol(port.Protocol))
		if !valid {
			return nil, nil, fmt.Errorf("the protocol %q is not valid", port.Protocol)
		}
		exposed[inside] = struct{}{}
		bindings[inside] = append(bindings[inside], network.PortBinding{HostIP: host, HostPort: strconv.Itoa(int(port.Host))})
	}
	return bindings, exposed, nil
}
