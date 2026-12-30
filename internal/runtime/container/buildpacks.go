package container

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	builderImage = "docker.io/paketobuildpacks/ubuntu-noble-builder:0.0.255"
	// runImage is below the app in the result. Only the export reads it.
	runImage    = "docker.io/paketobuildpacks/ubuntu-noble-run:0.0.182"
	platformAPI = "0.14"
	// builderUser is the user of the builder image that owns the source and the layers.
	builderUser = "1001:1001"
	labelPhase  = "io.firekeeper.phase"
	// analyzedPath is outside the volumes, so the app cannot choose the image that the export reads.
	analyzedPath = "/firekeeper/analyzed.toml"
	metadataPath = "/layers/config/metadata.toml"
)

// processType finds the names of the start commands in the metadata of a build.
var processType = regexp.MustCompile(`(?m)^ *type = "([^"]+)"$`)

// phase is one program of the lifecycle of Cloud Native Buildpacks, in a container of its own.
type phase struct {
	name        string
	command     []string
	environment []string
	user        string
	network     container.NetworkMode
	rights      []string
	// target is the image that the export saves.
	target string
}

// lifecycle runs the phases of one build. A phase that fails ends the build.
type lifecycle struct {
	*Driver
	request runtime.BuildRequest
	// settings is an archive with the files that no phase can change for the next one.
	settings []byte
	// source is the container with the source and the layers.
	source string
}

// buildWithBuildpacks builds an app without a Dockerfile and saves it as image. Only the export, which runs no code of the
// app, knows the password of the registry and reaches it.
func (d *Driver) buildWithBuildpacks(ctx context.Context, request runtime.BuildRequest, image string) error {
	if err := d.CleanBuilds(ctx); err != nil {
		return err
	}
	defer func() {
		if err := d.CleanBuilds(context.WithoutCancel(ctx)); err != nil {
			fmt.Fprintln(request.Log, "The node could not delete the files of the build:", err)
		}
	}()
	if err := d.pullBuilder(ctx, request.Log); err != nil {
		return err
	}
	build := lifecycle{Driver: d, request: request}
	var err error
	if build.settings, err = settingsArchive(request.Environment); err != nil {
		return err
	}
	if build.source, err = build.prepareSource(ctx); err != nil {
		return err
	}
	if _, err := build.run(ctx, phase{name: "detect", network: "bridge", command: []string{"/cnb/lifecycle/detector", "-platform", "/platform"}}); err != nil {
		return err
	}
	builder, err := build.run(ctx, phase{name: "build", network: "bridge", command: []string{"/cnb/lifecycle/builder", "-platform", "/platform"}})
	if err != nil {
		return err
	}
	process, err := d.mainProcess(ctx, builder)
	if err != nil {
		return err
	}
	password, err := d.registryLogin()
	if err != nil {
		return err
	}
	// The registry listens only on the loopback address of the host.
	_, err = build.run(ctx, phase{name: "export", network: "host", environment: []string{"CNB_REGISTRY_AUTH=" + password},
		command: []string{"/cnb/lifecycle/exporter", "-process-type", process}, target: image})
	return err
}

func (d *Driver) pullBuilder(ctx context.Context, log io.Writer) error {
	if _, err := d.client.ImageInspect(ctx, builderImage); err == nil || !errdefs.IsNotFound(err) {
		return err
	}
	fmt.Fprintln(log, "Downloading the buildpacks. The first build of a node needs about 6 GB on its disk.")
	_, err := d.Pull(ctx, builderImage)
	return err
}

// prepareSource returns a container whose volumes have the source and the place for the layers.
func (l lifecycle) prepareSource(ctx context.Context) (id string, err error) {
	id, err = l.createPhase(ctx, phase{
		name: "source", user: "0", network: "none", rights: []string{"CHOWN", "DAC_OVERRIDE"},
		command: []string{"/bin/chown", "-R", "-h", builderUser, "/workspace", "/layers"},
	})
	if err != nil {
		return "", err
	}
	if _, err := l.client.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/workspace", Content: l.request.Archive}); err != nil {
		return "", fmt.Errorf("copy the source: %w", err)
	}
	return id, l.runPhase(ctx, id, "source")
}

// run runs one program of the lifecycle and returns its container.
func (l lifecycle) run(ctx context.Context, phase phase) (id string, err error) {
	phase.user = builderUser
	phase.environment = append(phase.environment, "CNB_PLATFORM_API="+platformAPI)
	phase.command = append(phase.command, "-app", "/workspace", "-layers", "/layers", "-analyzed", analyzedPath)
	if phase.target != "" {
		phase.command = append(phase.command, phase.target)
	}
	if id, err = l.createPhase(ctx, phase); err != nil {
		return "", err
	}
	if _, err := l.client.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: bytes.NewReader(l.settings)}); err != nil {
		return "", fmt.Errorf("copy the settings: %w", err)
	}
	return id, l.runPhase(ctx, id, phase.name)
}

func (l lifecycle) createPhase(ctx context.Context, phase phase) (id string, err error) {
	configuration := &container.Config{
		Image: builderImage, Entrypoint: phase.command, Env: phase.environment, User: phase.user, AttachStdout: true, AttachStderr: true,
		Labels: map[string]string{labelHelper: l.authority, labelPhase: l.authority},
	}
	var volumesFrom []string
	if l.source != "" {
		volumesFrom = []string{l.source}
	} else {
		configuration.Volumes = map[string]struct{}{"/workspace": {}, "/layers": {}}
	}
	created, err := l.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "fk-build-" + l.authority + "-" + phase.name, Config: configuration,
		HostConfig: &container.HostConfig{
			NetworkMode: phase.network, VolumesFrom: volumesFrom, CapDrop: []string{"ALL"}, CapAdd: phase.rights,
			SecurityOpt: []string{"no-new-privileges"}, LogConfig: container.LogConfig{Type: "none"},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			// Equal limits switch swap off.
			Resources: container.Resources{Memory: l.request.MemoryBytes, MemorySwap: l.request.MemoryBytes},
		},
	})
	return created.ID, err
}

// runPhase runs a container to its end.
func (l lifecycle) runPhase(ctx context.Context, id, name string) error {
	if err := l.runAttached(ctx, id, l.request.Log); err != nil {
		return err
	}
	waiting := l.client.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case err := <-waiting.Error:
		return err
	case result := <-waiting.Result:
		switch result.StatusCode {
		case 0:
			return nil
		case 20, 21: // only the detection ends with these
			fmt.Fprintln(l.request.Log, "No buildpack knows this app. Add a Dockerfile, or see https://paketo.io/docs/ for the files that they look for.")
		}
		return fmt.Errorf("the step %q ended with status %d", name, result.StatusCode)
	}
}

// mainProcess returns the start command of the app: the one with the name web, or else the first one.
func (d *Driver) mainProcess(ctx context.Context, builder string) (string, error) {
	result, err := d.client.CopyFromContainer(ctx, builder, client.CopyFromContainerOptions{SourcePath: metadataPath})
	if err != nil {
		return "", fmt.Errorf("read the result of the buildpacks: %w", err)
	}
	defer result.Content.Close()
	archive := tar.NewReader(result.Content)
	if _, err := archive.Next(); err != nil {
		return "", err
	}
	metadata, err := io.ReadAll(io.LimitReader(archive, 1<<20))
	if err != nil {
		return "", err
	}
	return processIn(metadata)
}

func processIn(metadata []byte) (string, error) {
	first := ""
	for _, match := range processType.FindAllSubmatch(metadata, -1) {
		name := string(match[1])
		if name == "web" {
			return name, nil
		}
		if first == "" {
			first = name
		}
	}
	if first == "" {
		return "", errors.New("the buildpacks found no start command. Add a file named Procfile with the line: web: COMMAND")
	}
	return first, nil
}

// settingsArchive has the variables of the build and the image below the app.
func settingsArchive(environment map[string]string) ([]byte, error) {
	files := map[string]string{
		analyzedPath: fmt.Sprintf("[run-image]\n  reference = %q\n", runImage),
	}
	for name, text := range environment {
		files["/platform/env/"+name] = text
	}
	var content bytes.Buffer
	archive := tar.NewWriter(&content)
	for _, directory := range []string{"firekeeper/", "platform/", "platform/env/"} {
		if err := archive.WriteHeader(&tar.Header{Name: directory, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := archive.WriteHeader(&tar.Header{Name: name[1:], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[name]))}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(archive, files[name]); err != nil {
			return nil, err
		}
	}
	return content.Bytes(), archive.Close()
}

func (d *Driver) registryLogin() (string, error) {
	login := base64.StdEncoding.EncodeToString([]byte("firekeeper:" + d.registry.Password))
	content, err := json.Marshal(map[string]string{d.registry.Address: "Basic " + login})
	return string(content), err
}

// CleanBuilds implements runtime.Containers. The source and the layers go with the last container that has them.
func (d *Driver) CleanBuilds(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, cleanBuildTimeout)
	defer cancel()
	list, err := d.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelPhase+"="+d.authority)})
	if err != nil {
		return err
	}
	for _, item := range list.Items {
		if err := d.removeHelper(ctx, item.ID); err != nil {
			return err
		}
	}
	if err := d.deleteSecrets(func(container string) bool { return !strings.HasPrefix(container, d.testName()) }); err != nil {
		return err
	}
	return d.removeTestNetwork(ctx)
}
