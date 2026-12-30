package container

import (
	"context"
	"fmt"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// testNetwork leads the tests to the internet. No stack has a network with this suffix.
func (d *Driver) testNetwork() string { return "fk-" + d.authority + ".tests" }

func (d *Driver) testName() string { return "fk-build-" + d.authority + "-tests" }

// Test implements runtime.Containers. The commands reach no private address, because they can be code of a pull request.
func (d *Driver) Test(ctx context.Context, request runtime.TestRequest) error {
	if err := d.CleanBuilds(ctx); err != nil {
		return err
	}
	defer func() {
		if err := d.CleanBuilds(context.WithoutCancel(ctx)); err != nil {
			fmt.Fprintln(request.Log, "The node could not delete the files of the tests:", err)
		}
	}()
	if request.Prepare != nil {
		if err := request.Prepare(ctx); err != nil {
			return err
		}
	}
	fmt.Fprintln(request.Log, "Running the tests in", request.Image)
	image, err := d.Pull(ctx, request.Image)
	if err != nil {
		return fmt.Errorf("download the image of the tests: %w", err)
	}
	id, err := d.startTests(ctx, image, request)
	if err != nil {
		return fmt.Errorf("prepare the tests: %w", err)
	}
	for _, command := range request.Commands {
		fmt.Fprintln(request.Log, "$", command)
		exitCode, err := d.Exec(ctx, id, runtime.ExecRequest{
			Command: []string{"sh", "-ec", command}, Input: strings.NewReader(""), Output: request.Log, ErrorOutput: request.Log,
		})
		if err != nil {
			return fmt.Errorf("the test %q did not end: %w", command, err)
		}
		if exitCode != 0 {
			return fmt.Errorf("the test %q failed with exit code %d", command, exitCode)
		}
	}
	return nil
}

// startTests starts a container that has the source and waits for commands.
func (d *Driver) startTests(ctx context.Context, image string, request runtime.TestRequest) (id string, err error) {
	d.networks.Lock()
	defer d.networks.Unlock()
	if err := d.ensureNetwork(ctx, d.testNetwork(), false); err != nil {
		return "", err
	}
	created, err := d.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: d.testName(),
		Config: &container.Config{
			Image: image, Entrypoint: []string{"sh", "-c", "while :; do sleep 60; done"}, Env: environment(request.Environment),
			// The source belongs to root.
			User: "0", WorkingDir: "/workspace", Volumes: map[string]struct{}{"/workspace": {}},
			Labels:      map[string]string{labelHelper: d.authority, labelPhase: d.authority},
			Healthcheck: healthCheck(nil),
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(d.testNetwork()), LogConfig: container.LogConfig{Type: "none"},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			// Equal limits switch swap off.
			Resources: container.Resources{Memory: request.MemoryBytes, MemorySwap: request.MemoryBytes},
		},
	})
	if err != nil {
		return "", err
	}
	if _, err := d.client.CopyToContainer(ctx, created.ID, client.CopyToContainerOptions{DestinationPath: "/workspace", Content: request.Archive}); err != nil {
		return "", fmt.Errorf("copy the source: %w", err)
	}
	if err := d.isolate(ctx, created.ID); err != nil {
		return "", err
	}
	_, err = d.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
	return created.ID, err
}

// StartTestDatabase implements runtime.Containers. The copy is isolated too, because a database can run programs for its user.
func (d *Driver) StartTestDatabase(ctx context.Context, request runtime.CreateRequest) (id string, err error) {
	configuration := *request.Intent.Container
	volumes := map[string]struct{}{}
	configuration.Ports, configuration.Mounts = nil, nil
	for _, wanted := range request.Intent.Container.Mounts {
		if wanted.Secret == "" {
			volumes[wanted.Path] = struct{}{}
		} else {
			configuration.Mounts = append(configuration.Mounts, wanted)
		}
	}
	request.Intent.Container = &configuration
	name := d.testName() + "." + request.Intent.Name
	options, err := d.options(name, request)
	if err != nil {
		return "", err
	}
	options.Config.Volumes = volumes
	options.Config.Labels = map[string]string{labelHelper: d.authority, labelPhase: d.authority, labelIsolated: "true"}
	options.HostConfig.NetworkMode = container.NetworkMode(d.testNetwork())
	options.NetworkingConfig = &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		d.testNetwork(): {Aliases: []string{request.Intent.Name}},
	}}
	if id, err = d.createTestDatabase(ctx, options); err != nil {
		return "", err
	}
	return id, d.Start(ctx, id)
}

func (d *Driver) createTestDatabase(ctx context.Context, options client.ContainerCreateOptions) (id string, err error) {
	d.networks.Lock()
	defer d.networks.Unlock()
	if err := d.ensureNetwork(ctx, d.testNetwork(), false); err != nil {
		return "", err
	}
	created, err := d.client.ContainerCreate(ctx, options)
	return created.ID, err
}

// removeTestNetwork does nothing when no test left its network behind.
func (d *Driver) removeTestNetwork(ctx context.Context) error {
	d.networks.Lock()
	defer d.networks.Unlock()
	own, err := d.ownNetworks(ctx)
	if err != nil {
		return err
	}
	for _, name := range own {
		if name == d.testNetwork() {
			_, err = d.client.NetworkRemove(ctx, name, client.NetworkRemoveOptions{})
		}
	}
	return err
}
