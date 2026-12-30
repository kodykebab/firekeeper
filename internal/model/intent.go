// Package model holds the types that the controller and the agent share. It does no I/O.
package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// DesiredState is what the user wants a workload to be. The empty value is an error.
type DesiredState string

const (
	DesiredRunning DesiredState = "RUNNING"
	DesiredStopped DesiredState = "STOPPED"
	DesiredRemoved DesiredState = "REMOVED"
)

// Condition says when a dependency is good enough to start a workload.
type Condition string

const (
	ConditionStarted Condition = "started"
	ConditionHealthy Condition = "healthy"
)

// Default stop timeouts, used when a manifest sets none.
const (
	DefaultContainerStopTimeout = 30 * time.Second
	DefaultVMStopTimeout        = 120 * time.Second
)

// Intent is the desired state and configuration of one workload at one generation.
type Intent struct {
	WorkloadID string `json:"workload_id"`
	Stack      string `json:"stack"`
	Name       string `json:"name"`
	Generation uint64 `json:"generation"`
	// ContainerGeneration is an older generation whose container stays, because no later change affects it. Zero means
	// that this generation needs a container of its own.
	ContainerGeneration uint64       `json:"container_generation,omitempty"`
	Desired             DesiredState `json:"desired"`
	StopTimeout         Duration     `json:"stop_timeout"`

	// Exactly one of Container and VM is set.
	Container *Container `json:"container,omitempty"`
	VM        *VM        `json:"vm,omitempty"`
	SSH       *SSH       `json:"ssh,omitempty"`

	// Volumes are the volumes that must be ready before a start. A VM lists all volumes of its stack.
	Volumes []Volume `json:"volumes,omitempty"`

	Health             *HealthCheck         `json:"health,omitempty"`
	RestartOnUnhealthy bool                 `json:"restart_on_unhealthy,omitempty"`
	DependsOn          map[string]Condition `json:"depends_on,omitempty"`
	// FreezeAfter is the time without use after which the agent freezes the container. Zero means never.
	FreezeAfter Duration `json:"freeze_after,omitempty"`
	// StopAfter is the time in the freezer after which the agent stops the container. Zero means never.
	StopAfter Duration `json:"stop_after,omitempty"`
	Route     *Route   `json:"route,omitempty"`
	// Task is set for a container that ends by itself.
	Task *Task `json:"task,omitempty"`
	// Calls are the requests that the agent sends to the workload at set times.
	Calls []Call `json:"calls,omitempty"`

	// Replaces is the ID of the existing container whose place this one took. Both have the same data, so the new one must
	// not run while the old one does.
	Replaces string `json:"replaces,omitempty"`

	// Restart goes up with each requested restart, and with each requested run of a task.
	Restart uint64 `json:"restart,omitempty"`
	// ForceStop lets the agent kill the workload. Only an admin request sets it.
	ForceStop bool `json:"force_stop,omitempty"`
	// ResolveOperation names an unresolved operation that the user has checked.
	ResolveOperation string `json:"resolve_operation,omitempty"`
}

// Container is the configuration of a container workload.
type Container struct {
	// Existing replaces all other fields except LAN.
	Existing *ExistingContainer `json:"existing,omitempty"`
	// Image is empty for a build that nobody deployed yet.
	Image       string           `json:"image"`
	Build       *Build           `json:"build,omitempty"`
	Pull        uint64           `json:"pull,omitempty"` // goes up when the user asks to resolve the tag again
	Command     []string         `json:"command,omitempty"`
	Arguments   []string         `json:"arguments,omitempty"`
	User        string           `json:"user,omitempty"`
	MemoryBytes int64            `json:"memory_bytes"`
	CPUs        float64          `json:"cpus,omitempty"`
	Init        bool             `json:"init,omitempty"`
	Environment map[string]Value `json:"environment,omitempty"`
	Mounts      []Mount          `json:"mounts,omitempty"`
	Ports       []Port           `json:"ports,omitempty"`
	LAN         bool             `json:"lan,omitempty"` // allows connections to private addresses
	// Isolate blocks private addresses for a container without build or route, because the manifest says so or an app of
	// its stack is public.
	Isolate bool `json:"isolate,omitempty"`
}

// Build says how to make the image from the source of an app.
type Build struct {
	Dockerfile string `json:"dockerfile"`
	// Buildpacks find out how to build an app without a Dockerfile.
	Buildpacks bool `json:"buildpacks,omitempty"`
	// Environment has the settings for buildpacks. The app does not see them.
	Environment map[string]string `json:"environment,omitempty"`
	// Tests must succeed before each build. Nil means none.
	Tests *Tests `json:"tests,omitempty"`
	// BeforeDeploy runs once with the built image on the app node before the switch.
	BeforeDeploy *DeployCommand `json:"before_deploy,omitempty"`
	// WaitFor names the GitHub results that must pass before deployment.
	WaitFor *GitHubChecks `json:"wait_for,omitempty"`
	// GitHub is the repository whose new commits Firekeeper deploys, or nil.
	GitHub *Repository `json:"github,omitempty"`
}

// DeployCommand is an executable and its arguments, without a shell.
type DeployCommand struct {
	Run     []string `json:"run"`
	Timeout Duration `json:"timeout"`
}

// GitHubChecks selects workflows by file name and commit statuses by context.
type GitHubChecks struct {
	Workflows []string `json:"workflows,omitempty"`
	Statuses  []string `json:"statuses,omitempty"`
	Timeout   Duration `json:"timeout"`
}

// Tests are commands that run next to the source of an app, in an image of their own.
type Tests struct {
	Image       string            `json:"image"`
	Commands    []string          `json:"commands"`
	Environment map[string]string `json:"environment,omitempty"`
	// Databases are workloads of the same stack. Each run gets an empty copy of them.
	Databases []string `json:"databases,omitempty"`
}

// Repository is the source of an app on GitHub.
type Repository struct {
	Name      string `json:"name"`                // owner/name
	Branch    string `json:"branch,omitempty"`    // empty means the default branch
	Directory string `json:"directory,omitempty"` // empty means the whole repository
	// PullRequest is the number of a pull request that replaces the branch, or zero.
	PullRequest int `json:"pull_request,omitempty"`
}

// Value is a plain text value or a reference to a secret.
type Value struct {
	Text   string `json:"text,omitempty"`
	Secret string `json:"secret,omitempty"`
}

// IsVariable reports whether an environment variable can have the name.
func IsVariable(name string) bool { return name != "" && !strings.ContainsAny(name, "=\x00") }

// Mount puts a volume or a secret file into a container.
type Mount struct {
	Volume   string `json:"volume,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Port publishes a container port on the host.
type Port struct {
	Container uint16 `json:"container"`
	Host      uint16 `json:"host"`
	LAN       bool   `json:"lan,omitempty"`
	Protocol  string `json:"protocol"`
}

// Access is what a container can reach in the local network, and who can reach it.
type Access struct {
	LAN   bool   `json:"lan,omitempty"`
	Ports []Port `json:"ports,omitempty"`
}

// Access returns the access that the container has.
func (c Container) Access() Access { return Access{LAN: c.LAN, Ports: c.Ports} }

// SSH says how `fk ssh` reaches the SSH server inside the workload.
type SSH struct {
	User string `json:"user"`
	Port uint16 `json:"port"`
}

// HealthKind selects how the agent checks a workload.
type HealthKind string

const (
	HealthTCP     HealthKind = "tcp"
	HealthHTTP    HealthKind = "http"
	HealthRuntime HealthKind = "runtime"
)

// HealthCheck describes one health check.
type HealthCheck struct {
	Kind     HealthKind `json:"kind"`
	Port     uint16     `json:"port,omitempty"`
	Path     string     `json:"path,omitempty"`
	Interval Duration   `json:"interval"`
	Timeout  Duration   `json:"timeout"`
	Failures int        `json:"failures"`
}

// Volume is a directory on one node, identified by the UUID of its filesystem, or a volume of the runtime.
type Volume struct {
	Name           string `json:"name"`
	Directory      string `json:"directory"`
	FilesystemUUID string `json:"filesystem_uuid"`
	// Managed means that the agent creates the directory. It does this once, so lost data never looks like a new volume.
	Managed bool `json:"managed,omitempty"`
	// Existing is the name of a volume that another tool created in the runtime. It replaces the directory.
	Existing string `json:"existing,omitempty"`
	// Preview means that the volume starts empty for a preview, and that the agent deletes it together with the preview.
	Preview bool `json:"preview,omitempty"`
}

// Place says where the data is.
func (v Volume) Place() string {
	if v.Existing != "" {
		return "the runtime volume " + v.Existing
	}
	return v.Directory
}

// IsVM reports whether the workload is a VM.
func (i Intent) IsVM() bool { return i.VM != nil }

// IsService reports whether the workload is a container of Firekeeper that should run all the time.
func (i Intent) IsService() bool {
	return i.Desired == DesiredRunning && !i.IsVM() && !i.TakesOver() && i.Task == nil
}

// NextGeneration begins a change that needs a new container.
func (i *Intent) NextGeneration() {
	i.Generation++
	i.ContainerGeneration = 0
}

// InstanceGeneration returns the generation of the container that the intent wants.
func (i Intent) InstanceGeneration() uint64 {
	if i.ContainerGeneration != 0 {
		return i.ContainerGeneration
	}
	return i.Generation
}

// Exclusive reports whether two containers of the workload must never run together, because they
// would write to one volume or need the same port of the node.
func (i Intent) Exclusive() bool {
	return i.IsVM() || i.TakesOver() || len(i.Volumes) > 0 || len(i.Container.Ports) > 0
}

// Isolated reports whether the container must not connect to private addresses outside its stack.
func (i Intent) Isolated() bool {
	return !i.IsVM() && !i.TakesOver() && !i.Container.LAN && (i.Container.Build != nil || i.Route != nil || i.Container.Isolate)
}

// TaskProblem returns why the workload cannot be a task, or "".
func (i Intent) TaskProblem() string {
	if i.IsVM() || i.TakesOver() || len(i.Container.Ports) > 0 || i.Health != nil || i.FreezeAfter != 0 || i.Route != nil || len(i.Calls) > 0 || i.SSH != nil {
		return "a task is a container without ports, health, idle, route, calls and ssh"
	}
	return i.Task.Problem()
}

// SecretNames returns the names of the secrets that the workload needs.
func (i Intent) SecretNames() []string {
	if i.Container == nil {
		return nil
	}
	names := map[string]bool{}
	for _, value := range i.Container.Environment {
		names[value.Secret] = true
	}
	for _, mount := range i.Container.Mounts {
		names[mount.Secret] = true
	}
	delete(names, "")
	return slices.Sorted(maps.Keys(names))
}

// UsesSecret reports whether the workload needs the secret.
func (i Intent) UsesSecret(name string) bool { return slices.Contains(i.SecretNames(), name) }

// Validate checks the rules that every intent must obey, whatever its source.
func (i Intent) Validate() error {
	if i.WorkloadID == "" || i.Stack == "" || i.Name == "" {
		return fmt.Errorf("intent has no workload identity")
	}
	if i.Generation == 0 {
		return fmt.Errorf("workload %s: generation is zero", i.WorkloadID)
	}
	if i.ContainerGeneration > i.Generation || i.ContainerGeneration != 0 && i.IsVM() {
		return fmt.Errorf("workload %s: container generation %d is not valid", i.WorkloadID, i.ContainerGeneration)
	}
	switch i.Desired {
	case DesiredRunning, DesiredStopped, DesiredRemoved:
	default:
		return fmt.Errorf("workload %s: desired state %q is not valid", i.WorkloadID, i.Desired)
	}
	if (i.Container == nil) == (i.VM == nil) {
		return fmt.Errorf("workload %s: must be either a container or a VM", i.WorkloadID)
	}
	if i.Replaces != "" && (i.IsVM() || i.TakesOver() || !containerIDPattern.MatchString(i.Replaces)) {
		return fmt.Errorf("workload %s: only a new container can replace an existing one", i.WorkloadID)
	}
	if i.StopTimeout <= 0 {
		return fmt.Errorf("workload %s: stop timeout is not positive", i.WorkloadID)
	}
	if i.ForceStop && i.Desired == DesiredRunning {
		return fmt.Errorf("workload %s: a forced stop needs a stopped or removed state", i.WorkloadID)
	}
	if i.RestartOnUnhealthy && (i.Health == nil || i.IsVM()) {
		return fmt.Errorf("workload %s: restart on unhealthy needs a container with a health check", i.WorkloadID)
	}
	if i.Container != nil {
		if err := i.Container.Problem(); err != nil {
			return fmt.Errorf("workload %s: %w", i.WorkloadID, err)
		}
	}
	if i.VM != nil {
		if err := i.VMProblem(); err != nil {
			return fmt.Errorf("workload %s: %w", i.WorkloadID, err)
		}
	}
	if i.FreezeAfter != 0 && (i.FreezeAfter < 0 || i.IsVM() || i.TakesOver() || len(i.Container.Ports) > 0) {
		return fmt.Errorf("workload %s: only a container without ports can freeze when it is idle", i.WorkloadID)
	}
	if i.StopAfter != 0 && (i.StopAfter < 0 || i.FreezeAfter == 0) {
		return fmt.Errorf("workload %s: only a container that freezes can stop when it is idle", i.WorkloadID)
	}
	if i.Task != nil {
		if problem := i.TaskProblem(); problem != "" {
			return fmt.Errorf("workload %s: %s", i.WorkloadID, problem)
		}
	}
	if problem := i.CallProblem(); problem != "" {
		return fmt.Errorf("workload %s: %s", i.WorkloadID, problem)
	}
	if i.Route != nil && i.Route.Problem() != "" {
		return fmt.Errorf("workload %s: %s", i.WorkloadID, i.Route.Problem())
	}
	return nil
}

// Encode returns the one encoding of the intent. The content hash covers these bytes.
func (i Intent) Encode() ([]byte, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(i)
}

// DecodeIntent reads an encoded intent. It rejects fields that this version does not know,
// so an old agent never enforces only a part of a newer intent.
func DecodeIntent(content []byte) (Intent, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var intent Intent
	if err := decoder.Decode(&intent); err != nil {
		return Intent{}, fmt.Errorf("decode intent: %w", err)
	}
	return intent, intent.Validate()
}

// ContentHash returns the hash that identifies the content of a generation.
func ContentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Duration is a time.Duration that is written as text, such as "30s".
type Duration time.Duration

// String leaves out the zeros that time.Duration adds, such as the ones in 1h0m0s.
func (d Duration) String() string {
	text := time.Duration(d).String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(text []byte) error {
	value, err := time.ParseDuration(string(text))
	*d = Duration(value)
	return err
}

// ChangedFields returns the names of the fields that differ, such as "container.image".
func (i Intent) ChangedFields(other Intent) ([]string, error) {
	mine, err := i.fields()
	if err != nil {
		return nil, err
	}
	theirs, err := other.fields()
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for name, value := range mine {
		names[name] = !bytes.Equal(value, theirs[name])
	}
	for name := range theirs {
		if _, found := mine[name]; !found {
			names[name] = true
		}
	}
	maps.DeleteFunc(names, func(_ string, changed bool) bool { return !changed })
	return slices.Sorted(maps.Keys(names)), nil
}

func (i Intent) fields() (map[string]json.RawMessage, error) {
	container := i.Container
	i.Container = nil
	fields := map[string]json.RawMessage{}
	for prefix, part := range map[string]any{"": i, "container.": container} {
		content, err := json.Marshal(part)
		if err != nil {
			return nil, err
		}
		var values map[string]json.RawMessage
		if err := json.Unmarshal(content, &values); err != nil {
			return nil, err
		}
		for name, value := range values {
			fields[prefix+name] = value
		}
	}
	return fields, nil
}
