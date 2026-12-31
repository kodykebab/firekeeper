package manifest

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/distribution/reference"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/source"
)

const (
	minimumIdle        = 10 * time.Second
	defaultTaskTimeout = time.Hour
	defaultCallTimeout = 5 * time.Minute
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F-]{4,36}$`)
	// runtimeVolumePattern is the rule of Docker and Podman for the name of a volume.
	runtimeVolumePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
)

func (d document) stack() (Stack, error) {
	switch {
	case d.APIVersion != APIVersion:
		return Stack{}, fmt.Errorf("apiVersion must be %s", APIVersion)
	case d.Kind != Kind:
		return Stack{}, fmt.Errorf("kind must be %s", Kind)
	case !namePattern.MatchString(d.Name):
		return Stack{}, errors.New("name must have 1 to 32 lowercase letters, digits or hyphens")
	case len(d.Workloads) == 0:
		return Stack{}, errors.New("workloads is empty")
	}
	if err := d.Placement.Validate(d.Name); err != nil {
		return Stack{}, err
	}
	stack := Stack{Placement: d.Placement, Name: d.Name, Node: d.Node, Previews: d.Previews, ReplaceOnUnreachable: d.Replace}
	for _, name := range slices.Sorted(maps.Keys(d.Volumes)) {
		volume, err := d.Volumes[name].model(name)
		if err != nil {
			return Stack{}, fmt.Errorf("volumes.%s: %w", name, err)
		}
		stack.Volumes = append(stack.Volumes, volume)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Workloads)) {
		if !namePattern.MatchString(name) {
			return Stack{}, fmt.Errorf("workloads.%s: the name must have 1 to 32 lowercase letters, digits or hyphens", name)
		}
		intent, err := d.Workloads[name].intent(d)
		if err != nil {
			return Stack{}, fmt.Errorf("workloads.%s: %w", name, err)
		}
		intent.Volumes = neededVolumes(intent, stack.Volumes)
		intent.Stack, intent.Name = d.Name, name
		stack.Workloads = append(stack.Workloads, Workload{Intent: intent, StateSet: d.Workloads[name].State != ""})
	}
	var err error
	if stack.Backup, err = d.backupPolicy(); err != nil {
		return Stack{}, err
	}
	if stack.Links, err = d.links(); err != nil {
		return Stack{}, err
	}
	if err := d.checkCycles(); err != nil {
		return Stack{}, err
	}
	if err := stack.checkPreviews(); err != nil {
		return Stack{}, err
	}
	if err := stack.checkReplacement(); err != nil {
		return Stack{}, err
	}
	if stack.Node == "" {
		if reason := stack.needsNode(); reason != "" {
			return Stack{}, errors.New("node is required, because " + reason)
		}
	}
	return stack, d.checkHostPorts()
}

// checkReplacement refuses a stack whose second copy could damage something.
func (s Stack) checkReplacement() error {
	switch {
	case !s.ReplaceOnUnreachable:
		return nil
	case s.Node != "":
		return errors.New("replace_on_unreachable: leave out node, because Firekeeper then changes the node")
	case len(s.Volumes) > 0:
		return errors.New("replace_on_unreachable: the stack must have no volumes, because the data stays on the lost node")
	}
	for _, workload := range s.Workloads {
		if intent := workload.Intent; intent.IsVM() || intent.TakesOver() {
			return fmt.Errorf("replace_on_unreachable: %s cannot run twice", intent.Name)
		}
	}
	return nil
}

// needsNode tells what exists on one node only.
func (s Stack) needsNode() string {
	for _, volume := range s.Volumes {
		switch {
		case volume.Existing != "":
			return "the volume " + volume.Name + " exists already"
		case !volume.Managed:
			return "the volume " + volume.Name + " names a directory"
		}
	}
	for _, workload := range s.Workloads {
		if intent := workload.Intent; intent.TakesOver() || intent.IsVM() && !intent.CreatesVM() {
			return intent.Name + " exists already"
		}
	}
	return ""
}

func (v volume) model(name string) (model.Volume, error) {
	switch {
	case !namePattern.MatchString(name):
		return model.Volume{}, errors.New("the name must have 1 to 32 lowercase letters, digits or hyphens")
	case v == volume{}:
		return model.Volume{Name: name, Managed: true}, nil
	case v.Existing != "" && (v != volume{Existing: v.Existing} || !runtimeVolumePattern.MatchString(v.Existing)):
		return model.Volume{}, errors.New("existing must be the name of a volume in the runtime, without other keys")
	case v.Existing != "":
		return model.Volume{Name: name, Existing: v.Existing}, nil
	case !path.IsAbs(v.Directory) || path.Clean(v.Directory) != v.Directory || v.Directory == "/":
		return model.Volume{}, errors.New("directory must be a clean absolute path below /")
	case !uuidPattern.MatchString(v.Filesystem):
		return model.Volume{}, errors.New("filesystem must be the UUID of a filesystem")
	}
	return model.Volume{Name: name, Directory: v.Directory, FilesystemUUID: v.Filesystem}, nil
}

func neededVolumes(intent model.Intent, volumes []model.Volume) []model.Volume {
	if intent.IsVM() {
		return volumes
	}
	var needed []model.Volume
	for _, volume := range volumes {
		if slices.ContainsFunc(intent.Container.Mounts, func(mount model.Mount) bool { return mount.Volume == volume.Name }) {
			needed = append(needed, volume)
		}
	}
	return needed
}

func (w workload) intent(d document) (model.Intent, error) {
	intent := model.Intent{Desired: model.DesiredRunning, StopTimeout: model.Duration(w.StopTimeout)}
	switch w.State {
	case "", "running":
	case "stopped":
		intent.Desired = model.DesiredStopped
	default:
		return intent, errors.New("state must be running or stopped")
	}
	if err := w.setKind(&intent, d); err != nil {
		return intent, err
	}
	if w.SSH != nil {
		if w.SSH.User == "" || strings.HasPrefix(w.SSH.User, "-") {
			return intent, errors.New("ssh.user is not valid")
		}
		intent.SSH = &model.SSH{User: w.SSH.User, Port: w.SSH.Port}
		if intent.SSH.Port == 0 {
			intent.SSH.Port = 22
		}
	}
	if intent.IsVM() {
		if err := intent.VMProblem(); err != nil {
			return intent, err
		}
	}
	if err := w.setHealth(&intent); err != nil {
		return intent, err
	}
	if err := w.setIdle(&intent); err != nil {
		return intent, err
	}
	if w.Route != nil {
		route := model.Route(*w.Route)
		if problem := route.Problem(); problem != "" {
			return intent, errors.New(problem)
		}
		if intent.TakesOver() && !intent.Container.LAN {
			return intent, errors.New("a route to an existing container needs container.lan: true, because Firekeeper cannot keep this container away from your local network")
		}
		intent.Route = &route
	}
	for _, entry := range w.Calls {
		result := model.Call{Path: entry.Path, Port: entry.Port, Schedule: entry.Schedule, Timeout: model.Duration(cmp.Or(time.Duration(entry.Timeout), defaultCallTimeout))}
		if result.Port == 0 && intent.Route != nil {
			result.Port = intent.Route.Port
		}
		intent.Calls = append(intent.Calls, result)
	}
	if problem := intent.CallProblem(); problem != "" {
		return intent, errors.New("calls: " + problem)
	}
	if w.Task != nil {
		intent.Task = &model.Task{Schedule: w.Task.Schedule, Timeout: model.Duration(cmp.Or(time.Duration(w.Task.Timeout), defaultTaskTimeout))}
		if problem := intent.TaskProblem(); problem != "" {
			return intent, errors.New("task: " + problem)
		}
	}
	return intent, w.setDependencies(&intent, d)
}

func (w workload) setKind(intent *model.Intent, d document) error {
	switch {
	case (w.Container == nil) == (w.VM == nil):
		return errors.New("set either container or vm")
	case w.VM != nil:
		var err error
		if intent.VM, err = w.VM.model(); err != nil {
			return err
		}
		if intent.StopTimeout == 0 {
			intent.StopTimeout = model.Duration(model.DefaultVMStopTimeout)
		}
		return nil
	}
	if intent.StopTimeout == 0 {
		intent.StopTimeout = model.Duration(model.DefaultContainerStopTimeout)
	}
	specification, err := w.Container.model(d)
	intent.Container = specification
	return err
}

func (v vm) model() (*model.VM, error) {
	if v.Domain == "" {
		return &model.VM{New: &model.NewVM{
			Image: model.ImageURL(v.Image), SHA256: v.SHA256, MemoryBytes: int64(v.Memory), CPUs: cmp.Or(v.CPUs, 1),
			DiskBytes: int64(v.Disk), Network: cmp.Or(v.Network, "default"), Keys: v.Keys,
		}}, nil
	}
	if !reflect.DeepEqual(v, vm{Domain: v.Domain}) {
		return nil, errors.New("vm: an existing VM keeps its own settings. Only domain is possible")
	}
	if len(v.Domain) != 36 || !uuidPattern.MatchString(v.Domain) {
		return nil, errors.New("vm.domain must be the UUID of a libvirt domain")
	}
	return &model.VM{DomainUUID: strings.ToLower(v.Domain)}, nil
}

func (c container) model(d document) (*model.Container, error) {
	if c.Existing != nil {
		return c.takeover()
	}
	image, build, err := c.source()
	switch {
	case err != nil:
		return nil, err
	case c.Memory == 0:
		return nil, errors.New("container.memory is required")
	case c.CPUs < 0:
		return nil, errors.New("container.cpus must not be negative")
	}
	result := &model.Container{
		Image: image, Build: build, Command: c.Command, Arguments: c.Arguments,
		User: c.User, MemoryBytes: int64(c.Memory), CPUs: c.CPUs, Init: c.Init, LAN: c.LAN != nil && *c.LAN, Isolate: c.LAN != nil && !*c.LAN,
	}
	for name, value := range c.Env {
		if !model.IsVariable(name) {
			return nil, fmt.Errorf("container.env: %q is not a valid name", name)
		}
		if result.Environment == nil {
			result.Environment = map[string]model.Value{}
		}
		result.Environment[name] = model.Value(value)
	}
	paths := map[string]bool{}
	for _, mount := range c.Mounts {
		_, declared := d.Volumes[mount.Volume]
		switch {
		case (mount.Volume == "") == (mount.Secret == ""):
			return nil, errors.New("container.mounts: set either volume or secret")
		case mount.Volume != "" && !declared:
			return nil, fmt.Errorf("container.mounts: volume %q is not declared", mount.Volume)
		case !path.IsAbs(mount.Path) || path.Clean(mount.Path) != mount.Path || mount.Path == "/":
			return nil, fmt.Errorf("container.mounts: %q is not a clean absolute path below /", mount.Path)
		case paths[mount.Path]:
			return nil, fmt.Errorf("container.mounts: %s is used twice", mount.Path)
		}
		paths[mount.Path] = true
		result.Mounts = append(result.Mounts, model.Mount{
			Volume: mount.Volume, Secret: mount.Secret, Path: mount.Path, ReadOnly: mount.ReadOnly || mount.Secret != "",
		})
	}
	for _, port := range c.Ports {
		converted, err := port.model()
		if err != nil {
			return nil, fmt.Errorf("container.ports: %w", err)
		}
		result.Ports = append(result.Ports, converted)
	}
	return result, nil
}

// takeover returns the binding of an existing container, which has no other settings.
func (c container) takeover() (*model.Container, error) {
	rest := c
	rest.Existing, rest.LAN = nil, nil
	if !reflect.DeepEqual(rest, container{}) {
		return nil, errors.New("container: an existing container keeps its own settings. Only existing and lan are possible")
	}
	if c.LAN != nil && !*c.LAN {
		return nil, errors.New("container.lan: false is not possible, because Firekeeper cannot isolate an existing container")
	}
	result := &model.Container{Existing: &model.ExistingContainer{ID: c.Existing.ID, RestartPolicy: c.Existing.Restart}, LAN: c.LAN != nil}
	if err := result.Problem(); err != nil {
		return nil, fmt.Errorf("container.%w", err)
	}
	return result, nil
}

// source returns either the full name of an image or a build.
func (c container) source() (image string, built *model.Build, err error) {
	switch {
	case (c.Image == "") == (c.Build == nil):
		return "", nil, errors.New("container: set either image or build")
	case c.Build != nil:
		built, err = c.Build.model()
		return "", built, err
	}
	if image, err = fullName(c.Image); err != nil {
		return "", nil, fmt.Errorf("container.image: %w", err)
	}
	return image, nil, nil
}

// fullName makes every runtime use the same registry.
func fullName(image string) (string, error) {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", err
	}
	return reference.TagNameOnly(named).String(), nil
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// buildVariable is a name that can also be the name of a file.
var buildVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func hasFunctions(build model.Build) bool { return build.Dockerfile == source.FunctionsDockerfile }

func (b build) model() (*model.Build, error) {
	result := &model.Build{Buildpacks: b.Buildpacks}
	switch {
	case b.Buildpacks && b.Dockerfile != "", b.Functions && (b.Buildpacks || b.Dockerfile != ""):
		return nil, errors.New("container.build: set only one of dockerfile, buildpacks and functions")
	case b.Functions:
		result.Dockerfile = source.FunctionsDockerfile
	case !b.Buildpacks:
		if result.Dockerfile = cmp.Or(b.Dockerfile, "Dockerfile"); !cleanPath(result.Dockerfile) {
			return nil, errors.New("container.build.dockerfile must be a clean path inside the source")
		}
	}
	if len(b.Env) > 0 && !b.Buildpacks {
		return nil, errors.New("container.build.env needs buildpacks: true. A Dockerfile has its own settings")
	}
	var err error
	if result.Environment, err = buildVariables(b.Env); err != nil {
		return nil, fmt.Errorf("container.build.env: %w", err)
	}
	if command := b.BeforeDeploy; command != nil {
		if len(command.Run) == 0 || strings.TrimSpace(command.Run[0]) == "" || slices.ContainsFunc(command.Run, func(arg string) bool { return strings.ContainsRune(arg, 0) }) {
			return nil, errors.New("container.build.before_deploy.run needs an executable and optional arguments")
		}
		result.BeforeDeploy = &model.DeployCommand{Run: command.Run, Timeout: model.Duration(cmp.Or(time.Duration(command.Timeout), 10*time.Minute))}
	}
	if b.WaitFor != nil {
		if b.GitHub == "" {
			return nil, errors.New("container.build.wait_for needs github")
		}
		if result.WaitFor, err = b.WaitFor.model(); err != nil {
			return nil, fmt.Errorf("container.build.wait_for: %w", err)
		}
	}
	if b.Tests != nil {
		if result.Tests, err = b.Tests.model(); err != nil {
			return nil, fmt.Errorf("container.build.tests%w", err)
		}
	}
	switch {
	case b.GitHub == "" && (b.Branch != "" || b.Directory != "" || b.PullRequest != 0):
		return nil, errors.New("container.build: branch, pull_request and directory need github")
	case b.PullRequest < 0 || b.PullRequest != 0 && b.Branch != "":
		return nil, errors.New("container.build: set either branch or the number of a pull_request")
	case b.GitHub == "":
		return result, nil
	}
	if err := CheckRepository(b.GitHub, b.Directory); err != nil {
		return nil, fmt.Errorf("container.build.%w", err)
	}
	directory := b.Directory
	if directory == "." {
		directory = ""
	}
	result.GitHub = &model.Repository{Name: b.GitHub, Branch: b.Branch, Directory: directory, PullRequest: b.PullRequest}
	return result, nil
}

func (checks gitHubChecks) model() (*model.GitHubChecks, error) {
	if len(checks.Workflows)+len(checks.Statuses) == 0 {
		return nil, errors.New("name at least one workflow or commit status")
	}
	for index, name := range checks.Workflows {
		if strings.TrimSpace(name) != name || path.Base(name) != name || strings.ContainsAny(name, "@\\") || (path.Ext(name) != ".yml" && path.Ext(name) != ".yaml") {
			return nil, fmt.Errorf("use a workflow file name such as ci.yml instead of %q", name)
		}
		if slices.Contains(checks.Workflows[:index], name) {
			return nil, fmt.Errorf("workflow %q appears twice", name)
		}
	}
	seen := map[string]bool{}
	for _, name := range checks.Statuses {
		key := strings.ToLower(name)
		switch {
		case name == "" || strings.TrimSpace(name) != name:
			return nil, errors.New("a status needs a name without leading or trailing spaces")
		case strings.HasPrefix(key, "firekeeper/"):
			return nil, errors.New("an app cannot wait for a status from Firekeeper")
		case seen[key]:
			return nil, fmt.Errorf("status %q appears twice", name)
		}
		seen[key] = true
	}
	return &model.GitHubChecks{Workflows: checks.Workflows, Statuses: checks.Statuses, Timeout: model.Duration(cmp.Or(time.Duration(checks.Timeout), time.Hour))}, nil
}

// model returns errors that continue the path of the field.
func (t tests) model() (*model.Tests, error) {
	image, err := fullName(t.Image)
	if err != nil {
		return nil, fmt.Errorf(".image: %w", err)
	}
	if len(t.Run) == 0 || slices.ContainsFunc(t.Run, func(command string) bool { return strings.TrimSpace(command) == "" }) {
		return nil, errors.New(".run needs at least one command, and none can be empty")
	}
	environment, err := buildVariables(t.Env)
	if err != nil {
		return nil, fmt.Errorf(".env: %w", err)
	}
	for index, name := range t.Databases {
		if slices.Contains(t.Databases[:index], name) {
			return nil, fmt.Errorf(".databases has %q twice", name)
		}
	}
	return &model.Tests{Image: image, Commands: t.Run, Environment: environment, Databases: t.Databases}, nil
}

func buildVariables(values map[string]value) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := map[string]string{}
	for name, value := range values {
		if !buildVariable.MatchString(name) {
			return nil, fmt.Errorf("%q is not a valid name", name)
		}
		if value.Secret != "" {
			return nil, fmt.Errorf("%s cannot be a secret, because a build keeps no secrets", name)
		}
		result[name] = value.Text
	}
	return result, nil
}

// CheckRepository returns an error that starts with the name of the wrong field.
func CheckRepository(name, directory string) error {
	if !repositoryName.MatchString(name) || strings.HasSuffix(name, "/.") || strings.HasSuffix(name, "/..") {
		return errors.New("github must be a name such as owner/repository")
	}
	if directory != "" && !cleanPath(directory) {
		return errors.New("directory must be a clean path inside the repository")
	}
	return nil
}

func cleanPath(name string) bool { return filepath.IsLocal(name) && path.Clean(name) == name }

func (p port) model() (model.Port, error) {
	result := model.Port{Container: p.Container, Host: p.Host, Protocol: p.Protocol}
	if p.Container == 0 || p.Host == 0 {
		return result, errors.New("container and host are required")
	}
	switch p.Bind {
	case "", "loopback":
	case "lan":
		result.LAN = true
	default:
		return result, errors.New("bind must be loopback or lan")
	}
	switch p.Protocol {
	case "":
		result.Protocol = "tcp"
	case "tcp", "udp":
	default:
		return result, errors.New("protocol must be tcp or udp")
	}
	return result, nil
}

func (w workload) setIdle(intent *model.Intent) error {
	switch {
	case w.Idle == nil:
		return nil
	case w.VM != nil:
		return errors.New("idle needs a container")
	case w.Container.Existing != nil:
		return errors.New("idle does not work with an existing container, because Firekeeper does not see who uses its ports")
	case len(w.Container.Ports) > 0:
		return errors.New("idle does not work with container.ports, because Firekeeper does not see who uses a port of the node")
	case w.Idle.FreezeAfter < duration(minimumIdle):
		return fmt.Errorf("idle.freeze_after must be at least %s", minimumIdle)
	case w.Idle.StopAfter != 0 && w.Idle.StopAfter < duration(minimumIdle):
		return fmt.Errorf("idle.stop_after must be at least %s", minimumIdle)
	}
	intent.FreezeAfter, intent.StopAfter = model.Duration(w.Idle.FreezeAfter), model.Duration(w.Idle.StopAfter)
	return nil
}

func (w workload) setHealth(intent *model.Intent) error {
	switch w.OnUnhealthy {
	case "", "none":
	case "restart":
		if w.Health == nil || w.VM != nil {
			return errors.New("on_unhealthy: restart needs a container with a health check")
		}
		intent.RestartOnUnhealthy = true
	default:
		return errors.New("on_unhealthy must be none or restart")
	}
	if w.Health == nil {
		return nil
	}
	check := &model.HealthCheck{
		Interval: model.Duration(w.Health.Interval), Timeout: model.Duration(w.Health.Timeout), Failures: w.Health.Failures,
	}
	kinds := 0
	if w.Health.TCP != 0 {
		kinds, check.Kind, check.Port = kinds+1, model.HealthTCP, w.Health.TCP
	}
	if http := w.Health.HTTP; http != nil {
		kinds, check.Kind, check.Port, check.Path = kinds+1, model.HealthHTTP, http.Port, http.Path
		if http.Port == 0 || !strings.HasPrefix(http.Path, "/") {
			return errors.New("health.http needs a port and a path that starts with /")
		}
	}
	if w.Health.Runtime {
		kinds, check.Kind = kinds+1, model.HealthRuntime
		if w.VM != nil {
			return errors.New("health.runtime needs a container")
		}
	}
	if kinds != 1 || check.Failures < 0 {
		return errors.New("health needs exactly one of tcp, http and runtime")
	}
	if check.Interval == 0 {
		check.Interval = model.Duration(15 * time.Second)
	}
	if check.Timeout == 0 {
		check.Timeout = model.Duration(2 * time.Second)
	}
	if check.Failures == 0 {
		check.Failures = 3
	}
	intent.Health = check
	return nil
}
