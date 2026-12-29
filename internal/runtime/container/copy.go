package container

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	labelCopy = "io.firekeeper.copy"
	// copySuffix has a character that no name of a stack or a workload has.
	copySuffix = ".copy"
)

// StartCopy implements runtime.Containers. The label of the authority is absent, so the agent never takes a copy for the
// workload itself.
func (d *Driver) StartCopy(ctx context.Context, request runtime.CreateRequest) (id string, err error) {
	configuration := *request.Intent.Container
	configuration.Ports = nil
	request.Intent.Container = &configuration
	name, networkName := runtime.ContainerName(request.Intent)+copySuffix, stackNetwork(request.Intent.Stack)+copySuffix
	options, err := d.options(name, request)
	if err != nil {
		return "", err
	}
	options.Config.Labels = map[string]string{labelHelper: d.authority, labelCopy: d.authority}
	options.HostConfig.NetworkMode = container.NetworkMode(networkName)
	options.NetworkingConfig = &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		networkName: {Aliases: []string{request.Intent.Name}},
	}}
	d.networks.Lock()
	defer d.networks.Unlock()
	if err := d.ensureNetwork(ctx, networkName, true); err != nil {
		return "", err
	}
	created, err := d.client.ContainerCreate(ctx, options)
	if err != nil {
		return "", err
	}
	_, err = d.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
	return created.ID, err
}

// Copy implements runtime.Containers.
func (d *Driver) Copy(ctx context.Context, id string) (model.Instance, error) {
	result, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return model.Instance{}, err
	}
	return instance(result.Container), nil
}

// RemoveCopies implements runtime.Containers.
func (d *Driver) RemoveCopies(ctx context.Context) error {
	d.networks.Lock()
	defer d.networks.Unlock()
	filters := client.Filters{}.Add("label", labelCopy+"="+d.authority)
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return err
	}
	for _, item := range list.Items {
		if err := d.removeHelper(ctx, item.ID); err != nil {
			return err
		}
	}
	// A copy that nobody could create has files too.
	if err := d.deleteSecrets(func(container string) bool { return !strings.HasSuffix(container, copySuffix) }); err != nil {
		return err
	}
	own, err := d.ownNetworks(ctx)
	if err != nil {
		return err
	}
	own = slices.DeleteFunc(own, func(name string) bool { return !strings.HasSuffix(name, copySuffix) })
	for _, name := range own {
		if _, removeErr := d.client.NetworkRemove(ctx, name, client.NetworkRemoveOptions{}); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}
