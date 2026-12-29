package container

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	labelComposeService = "com.docker.compose.service"
	labelComposeProject = "com.docker.compose.project"
	labelComposeDepends = "com.docker.compose.depends_on"
	labelPodmanProject  = "io.podman.compose.project"
	// changesTimeout covers a runtime that compares many files.
	changesTimeout = 5 * time.Second
	// maximumFile is the size of a secret, which takes the place of a mounted file.
	maximumFile = 64 << 10
)

// Settings implements runtime.Containers.
func (d *Driver) Settings(ctx context.Context, id string) (model.ContainerSettings, error) {
	found, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return model.ContainerSettings{}, err
	}
	image, err := d.client.ImageInspect(ctx, found.Container.Image)
	if err != nil {
		return model.ContainerSettings{}, fmt.Errorf("the image of the container: %w", err)
	}
	reader := settingsReader{details: found.Container, image: image.Config}
	if reader.image == nil {
		reader.image = &dockerspec.DockerOCIImageConfig{}
	}
	reader.result.ID = found.Container.ID
	if reader.result.Container.Image, err = digest(found.Container.Config.Image, image.RepoDigests); err != nil {
		reader.problem("its image was built on this host, and no registry has it. Deploy the app with `fk deploy` instead")
	}
	reader.readProgram()
	reader.readLimits()
	reader.readHealth()
	reader.readNames()
	reader.readPorts()
	reader.readMounts()
	reader.checkRights()
	reader.noteRest()
	if err := d.readNetworks(ctx, &reader); err != nil {
		return model.ContainerSettings{}, err
	}
	d.readChanges(ctx, &reader)
	return reader.result, nil
}

// readNetworks looks for networks that a container of Firekeeper cannot use, and for the other containers in them.
func (d *Driver) readNetworks(ctx context.Context, r *settingsReader) error {
	if r.details.NetworkSettings == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(r.details.NetworkSettings.Networks)) {
		if endpoint := r.details.NetworkSettings.Networks[name]; endpoint != nil && endpoint.IPAMConfig != nil && endpoint.IPAMConfig.IPv4Address.IsValid() {
			r.note("it has no fixed address in the network %s any more", name)
		}
		if name == "bridge" || name == "podman" {
			continue // containers do not find each other by name there
		}
		found, err := d.client.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		if err != nil {
			return err
		}
		if driver := found.Network.Driver; driver != "bridge" && driver != "host" && driver != "null" {
			r.problem("it uses the network %s with the driver %s", name, driver)
		}
		for id, other := range found.Network.Containers {
			if id == r.details.ID {
				continue
			}
			if r.result.Neighbors == nil {
				r.result.Neighbors = map[string]string{}
			}
			r.result.Neighbors[id] = other.Name
		}
	}
	return nil
}

// readChanges looks for files that the new container will not have.
func (d *Driver) readChanges(ctx context.Context, r *settingsReader) {
	ctx, cancel := context.WithTimeout(ctx, changesTimeout)
	defer cancel()
	changes, err := d.client.ContainerDiff(ctx, r.details.ID, client.ContainerDiffOptions{})
	if err != nil {
		r.note("nobody knows if it keeps files outside its volumes, because the runtime did not answer")
		return
	}
	if files := lostFiles(changes.Changes, r.result.Mounts); len(files) > 0 {
		r.note("files outside its volumes stay in the old container: %s", someOf(files))
	}
}

// settingsReader translates the answer of the runtime. It names everything that has no counterpart.
type settingsReader struct {
	details container.InspectResponse
	image   *dockerspec.DockerOCIImageConfig
	result  model.ContainerSettings
}

func (r *settingsReader) note(format string, values ...any) {
	r.result.Notes = append(r.result.Notes, fmt.Sprintf(format, values...))
}

func (r *settingsReader) problem(format string, values ...any) {
	r.result.Problems = append(r.result.Problems, fmt.Sprintf(format, values...))
}

// readProgram leaves out what the image says already.
func (r *settingsReader) readProgram() {
	present, target := r.details.Config, &r.result.Container
	if !slices.Equal(present.Entrypoint, r.image.Entrypoint) {
		target.Command, target.Arguments = present.Entrypoint, present.Cmd // the runtime ignores the arguments of the image then
	} else if !slices.Equal(present.Cmd, r.image.Cmd) {
		target.Arguments = present.Cmd
	}
	if present.User != r.image.User {
		target.User = present.User
	}
	if present.WorkingDir != r.image.WorkingDir && path.Clean("/"+present.WorkingDir) != path.Clean("/"+r.image.WorkingDir) {
		r.problem("it starts in the directory %s, and its image in %s", present.WorkingDir, path.Clean("/"+r.image.WorkingDir))
	}
	if signal := present.StopSignal; signal != "" && signal != r.image.StopSignal && signal != "SIGTERM" && signal != "15" {
		r.note("it stops with the signal of its image and not with %s", signal)
	}
	if present.Tty || present.OpenStdin {
		r.note("it has no terminal any more")
	}
	if name := present.Hostname; name != "" && !strings.HasPrefix(r.details.ID, name) {
		r.note("its host name %s is gone", name)
	}
	if init := r.details.HostConfig.Init; init != nil {
		target.Init = *init
	}
	if present.StopTimeout != nil && *present.StopTimeout > 0 {
		r.result.StopTimeout = model.Duration(time.Duration(*present.StopTimeout) * time.Second)
	}
	for _, variable := range present.Env {
		name, value, _ := strings.Cut(variable, "=")
		if slices.Contains(r.image.Env, variable) || name == "container" || name == "TERM" && value == "xterm" || variable == "HOME=/root" || name == "HOSTNAME" && value == present.Hostname {
			continue
		}
		if target.Environment == nil {
			target.Environment = map[string]model.Value{}
		}
		target.Environment[name] = model.Value{Text: value}
	}
}

func (r *settingsReader) readLimits() {
	resources, target := r.details.HostConfig.Resources, &r.result.Container
	target.MemoryBytes, target.CPUs = resources.Memory, float64(resources.NanoCPUs)/1e9
	if target.CPUs == 0 && resources.CPUQuota > 0 && resources.CPUPeriod > 0 {
		target.CPUs = float64(resources.CPUQuota) / float64(resources.CPUPeriod)
	}
}

func (r *settingsReader) readHealth() {
	check := r.details.Config.Healthcheck
	switch {
	case check == nil || len(check.Test) == 0 || check.Test[0] == "NONE":
	case r.image.Healthcheck != nil && slices.Equal(check.Test, r.image.Healthcheck.Test):
		r.result.ImageHealth = true
	default:
		r.result.HealthCommand = strings.Join(check.Test[1:], " ")
	}
}

func (r *settingsReader) readNames() {
	labels, name := r.details.Config.Labels, strings.TrimPrefix(r.details.Name, "/")
	service := labels[labelComposeService]
	if r.result.Project = labels[labelComposeProject]; r.result.Project == "" {
		r.result.Project = labels[labelPodmanProject]
	}
	if service != "" {
		r.result.Names = append(r.result.Names, service)
	}
	generated := func(separator string) bool {
		number, found := strings.CutPrefix(name, r.result.Project+separator+service+separator)
		_, err := strconv.Atoi(number)
		return found && err == nil
	}
	if service == "" || !generated("-") && !generated("_") {
		r.result.Names = append(r.result.Names, name)
	}
	// The label looks like "db:service_healthy:false,cache:service_started:true".
	for part := range strings.SplitSeq(labels[labelComposeDepends], ",") {
		needed, rest, _ := strings.Cut(part, ":")
		if needed == "" {
			continue
		}
		if r.result.DependsOn == nil {
			r.result.DependsOn = map[string]model.Condition{}
		}
		r.result.DependsOn[needed] = model.ConditionStarted
		if strings.HasPrefix(rest, "service_healthy") {
			r.result.DependsOn[needed] = model.ConditionHealthy
		}
	}
}

func (r *settingsReader) readPorts() {
	present := network.PortMap{}
	if r.details.NetworkSettings != nil {
		present = r.details.NetworkSettings.Ports
	}
	for inside, bindings := range r.details.HostConfig.PortBindings {
		for index, binding := range bindings {
			port := model.Port{Container: inside.Num(), Protocol: string(inside.Proto()), LAN: !binding.HostIP.IsLoopback()}
			number, _ := strconv.ParseUint(binding.HostPort, 10, 16)
			if number == 0 {
				if index < len(present[inside]) {
					number, _ = strconv.ParseUint(present[inside][index].HostPort, 10, 16)
				}
				if number == 0 {
					number = uint64(port.Container)
				}
				r.note("its port %d had a random number on the host. Now it is always %d", port.Container, number)
			}
			port.Host = uint16(number)
			if !slices.Contains(r.result.Container.Ports, port) { // IPv4 and IPv6 have an entry each
				r.result.Container.Ports = append(r.result.Container.Ports, port)
			}
		}
	}
	slices.SortFunc(r.result.Container.Ports, func(a, b model.Port) int { return int(a.Host) - int(b.Host) })
	if r.details.HostConfig.PublishAllPorts {
		r.note("it published every port of its image. Name the ports that you need")
	}
}

// hostFiles come from the host and mean nothing in the new container.
var hostFiles = []string{"/etc/localtime", "/etc/timezone", "/etc/hosts", "/etc/resolv.conf"}

func (r *settingsReader) readMounts() {
	for _, present := range r.details.Mounts {
		found := model.OldMount{Path: path.Clean(present.Destination), ReadOnly: !present.RW}
		switch {
		case present.Type == mount.TypeTmpfs:
			continue // noteRest names it
		case present.Type == mount.TypeVolume && present.Name != "":
			found.Volume.Existing = present.Name
		case present.Type != mount.TypeBind:
			r.problem("Firekeeper has no mount of the type %s, which it uses at %s", present.Type, found.Path)
			continue
		case slices.Contains(hostFiles, present.Source):
			r.note("it does not see %s of the host any more", present.Source)
			continue
		default:
			if problem := r.readBind(present.Source, &found); problem != "" {
				r.problem("%s", problem)
				continue
			}
		}
		r.result.Mounts = append(r.result.Mounts, found)
	}
	slices.SortFunc(r.result.Mounts, func(a, b model.OldMount) int { return strings.Compare(a.Path, b.Path) })
}

func (r *settingsReader) readBind(source string, target *model.OldMount) (problem string) {
	for _, private := range []string{"/proc", "/sys", "/dev", "/run", "/var/run"} {
		if source == "/" || source == private || strings.HasPrefix(source, private+"/") {
			return "it uses " + source + " of the host"
		}
	}
	information, err := os.Stat(source)
	switch {
	case errors.Is(err, os.ErrPermission):
		return "the user of the agent cannot open " + source
	case err != nil:
		return err.Error()
	case information.IsDir():
		target.Volume.Directory = filepath.Clean(source)
		return ""
	case !information.Mode().IsRegular():
		return "it uses " + source + " of the host"
	case information.Size() == 0 || information.Size() > maximumFile:
		return "it mounts the file " + source + ", and Firekeeper can only take over a file with 1 byte to 64 KiB"
	}
	if target.File, err = os.ReadFile(source); err != nil {
		return "the user of the agent cannot read " + source
	}
	r.note("it gets a copy of the file %s as a secret. Later changes of the file do not reach it", source)
	if !target.ReadOnly {
		r.note("it cannot write to %s any more", target.Path)
	}
	target.ReadOnly = true
	return ""
}

// checkRights refuses what the new container would need and Firekeeper never gives.
func (r *settingsReader) checkRights() {
	host := r.details.HostConfig
	for _, check := range []struct {
		found   bool
		problem string
	}{
		{host.NetworkMode.IsHost(), "it uses the network of the host"},
		{host.NetworkMode.IsContainer(), "it uses the network of another container"},
		{host.NetworkMode.IsNone(), "it has no network"},
		{host.Privileged, "it is privileged"},
		{len(host.Devices) > 0 || len(host.DeviceRequests) > 0 || len(host.DeviceCgroupRules) > 0, "it uses devices of the host"},
		{host.PidMode.IsHost() || host.PidMode.IsContainer(), "it sees the processes outside of it"},
		{host.IpcMode.IsHost() || host.IpcMode.IsContainer(), "it shares memory with processes outside of it"},
		{host.UTSMode.IsHost(), "it uses the host name of the host"},
	} {
		if check.found {
			r.problem("%s", check.problem)
		}
	}
	if added := addedCapabilities(r.details); len(added) > 0 {
		r.problem("it has more rights than normal: %s", strings.Join(added, ", "))
	}
}

// addedCapabilities leaves out the ones that every container has. Podman lists them too.
func addedCapabilities(details container.InspectResponse) []string {
	normal := []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}
	return slices.DeleteFunc(slices.Clone(details.HostConfig.CapAdd), func(name string) bool {
		return slices.Contains(normal, strings.TrimPrefix(name, "CAP_"))
	})
}

// noteRest names the settings without a counterpart.
func (r *settingsReader) noteRest() {
	host := r.details.HostConfig
	var left []string
	for name, value := range map[string]any{
		"tmpfs": host.Tmpfs, "extra_hosts": host.ExtraHosts, "dns": host.DNS, "sysctls": host.Sysctls, "group_add": host.GroupAdd,
		"security_opt": host.SecurityOpt, "links": host.Links, "cpuset": host.CpusetCpus, "read_only": host.ReadonlyRootfs,
	} {
		if content := reflect.ValueOf(value); content.Kind() == reflect.Bool && content.Bool() || content.Kind() != reflect.Bool && content.Len() > 0 {
			left = append(left, name)
		}
	}
	if size := host.ShmSize; size != 0 && size != 64<<20 && size != 65536000 {
		left = append(left, "shm_size")
	}
	if len(left) > 0 {
		slices.Sort(left)
		r.note("left out %s", strings.Join(left, ", "))
	}
	var labels []string
	for name, value := range r.details.Config.Labels {
		known := strings.HasPrefix(name, "com.docker.compose.") || strings.HasPrefix(name, "io.podman.compose.") || strings.HasPrefix(name, "com.docker.desktop.")
		if !known && r.image.Labels[name] != value {
			labels = append(labels, name)
		}
	}
	if len(labels) > 0 {
		slices.Sort(labels)
		r.note("left out its labels: %s. A proxy that reads them does not find the app any more", someOf(labels))
	}
}

// lostFiles returns the changed files outside the mounts that can matter.
func lostFiles(changes []container.FilesystemChange, mounts []model.OldMount) (files []string) {
	ignored := []string{"/tmp", "/run", "/var/run", "/var/tmp", "/var/cache", "/dev", "/proc", "/sys", "/root/.cache", "/.dockerenv", "/sbin/docker-init", "/run/podman-init", "/etc/hostname", "/etc/hosts", "/etc/resolv.conf", "/etc/mtab"}
	for _, mounted := range mounts {
		ignored = append(ignored, mounted.Path)
	}
	inside := func(directory, name string) bool { return name == directory || strings.HasPrefix(name, directory+"/") }
	var paths []string
	for _, change := range changes {
		if change.Kind != container.ChangeDelete {
			paths = append(paths, change.Path)
		}
	}
	// A directory comes right before what is in it, also when another name starts with its name.
	slices.SortFunc(paths, func(a, b string) int { return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/")) })
	for index, name := range paths {
		// A changed directory comes with what changed in it.
		parent := index+1 < len(paths) && inside(name, paths[index+1])
		mountPoint := slices.ContainsFunc(mounts, func(mounted model.OldMount) bool { return inside(name, mounted.Path) })
		if !parent && !mountPoint && !slices.ContainsFunc(ignored, func(directory string) bool { return inside(directory, name) }) {
			files = append(files, name)
		}
	}
	return files
}

func someOf(names []string) string {
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), len(names)-3)
}

var _ runtime.Containers = (*Driver)(nil)
