// Package compose turns a compose file into a draft of a stack. It changes nothing and names every setting that it leaves
// out.
package compose

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

const defaultMemoryMiB = 512

// Options are what the compose file does not say.
type Options struct {
	Node string
	// Name is the name of the stack. Empty takes the one of the file.
	Name string
	// Directory is the name of the directory of the file. It is the last choice for the name.
	Directory string
	// Variables fill the references such as ${TAG}.
	Variables map[string]string
	// ReadFile returns an env_file. It is nil when nobody can read one.
	ReadFile func(path string) ([]byte, error)
}

// Draft is a manifest that a person must check.
type Draft struct {
	Manifest string
	// Notes say what differs from the compose file.
	Notes []string
	// Secrets holds the values that the manifest only names.
	Secrets map[string]string
}

type converter struct {
	options   Options
	variables variables
	stack     manifest.Stack
	// names maps the services to their workloads.
	names map[string]string
	// checked holds the services with a health check.
	checked map[string]bool
	draft   Draft
}

// Convert reads a compose file.
func Convert(text []byte, options Options) (Draft, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(text, &root); err != nil {
		return Draft{}, err
	}
	c := &converter{
		options: options, names: map[string]string{}, checked: map[string]bool{}, draft: Draft{Secrets: map[string]string{}},
		variables: variables{values: options.Variables, used: map[string]bool{}, missing: map[string]bool{}},
	}
	c.variables.fill(&root)
	var content file
	if err := root.Decode(&content); err != nil {
		return Draft{}, err
	}
	if len(content.Services) == 0 {
		return Draft{}, errors.New("the file has no services")
	}
	if err := c.convert(content); err != nil {
		return Draft{}, err
	}
	exported, err := manifest.Export(c.stack)
	if err != nil {
		return Draft{}, err
	}
	if _, err := manifest.Parse(strings.NewReader(string(exported))); err != nil {
		return Draft{}, fmt.Errorf("the file has a setting that Firekeeper cannot use: %w", err)
	}
	c.draft.Manifest = string(exported)
	for _, name := range slices.Sorted(maps.Keys(c.variables.used)) {
		if value := options.Variables[name]; secretVariable.MatchString(name) && value != "" && strings.Contains(c.draft.Manifest, value) {
			c.note("the manifest contains the value of %s as plain text, such as in the arguments of a program", name)
		}
	}
	return c.draft, nil
}

func (c *converter) note(format string, values ...any) {
	c.draft.Notes = append(c.draft.Notes, fmt.Sprintf(format, values...))
}

func (c *converter) convert(content file) error {
	c.stack = manifest.Stack{Name: validName(c.options.Name, content.Name, c.options.Directory), Node: c.options.Node}
	if c.stack.Name == "" {
		return errors.New("the file has no name, so choose one for the stack")
	}
	taken := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(content.Services)) {
		c.names[name] = validName(name)
		if c.names[name] == "" || taken[c.names[name]] {
			return fmt.Errorf("the service %q needs a name of its own with letters or digits", name)
		}
		taken[c.names[name]] = true
		if c.names[name] != name {
			c.note("%s is now %s. Change the addresses that use the old name", name, c.names[name])
		}
		check := content.Services[name].Healthcheck
		c.checked[name] = check != nil && healthOf(*check) != nil
	}
	for _, name := range slices.Sorted(maps.Keys(content.Services)) {
		if err := c.addService(name, content.Services[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, volume := range c.stack.Volumes {
		c.note("the volume %s starts empty. The guide says how to bring your old data", volume.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(content.Volumes)) {
		c.nameRest("the volume "+name, content.Volumes[name])
	}
	c.nameRest("the file", content.Rest)
	if len(c.variables.missing) > 0 {
		c.note("these variables have no value and are empty now: %s", strings.Join(slices.Sorted(maps.Keys(c.variables.missing)), ", "))
	}
	return nil
}

// nameRest notes the keys without a meaning here. The extension keys of compose start with x-.
func (c *converter) nameRest(owner string, rest map[string]yaml.Node) {
	keys := slices.DeleteFunc(slices.Sorted(maps.Keys(rest)), func(key string) bool { return strings.HasPrefix(key, "x-") })
	if len(keys) > 0 {
		c.note("%s: left out %s", owner, strings.Join(keys, ", "))
	}
}

func (c *converter) addService(name string, source service) error {
	workload := c.names[name]
	container, err := c.container(name, source)
	if err != nil {
		return err
	}
	intent := model.Intent{Name: workload, Stack: c.stack.Name, Desired: model.DesiredRunning, StopTimeout: model.Duration(model.DefaultContainerStopTimeout), Container: container}
	if source.StopTimeout != "" {
		timeout, err := time.ParseDuration(source.StopTimeout)
		if err != nil {
			return fmt.Errorf("stop_grace_period: %w", err)
		}
		intent.StopTimeout = model.Duration(timeout)
	}
	if source.Healthcheck != nil && !source.Healthcheck.Disable {
		if intent.Health = healthOf(*source.Healthcheck); intent.Health == nil {
			c.note("%s: left out the health check, because Firekeeper runs no command in the container. Use a port or a page instead", workload)
		}
	}
	for _, needed := range slices.Sorted(maps.Keys(source.DependsOn)) {
		if err := c.addDependency(&intent, needed, source.DependsOn[needed]); err != nil {
			return err
		}
	}
	if source.Restart == "no" || source.Restart == "" {
		c.note("%s: Firekeeper starts it again when it ends. Compose does not", workload)
	}
	c.nameRest(workload, source.Rest)
	c.nameRest(workload+": deploy", source.Deploy.Rest)
	c.stack.Workloads = append(c.stack.Workloads, manifest.Workload{Intent: intent})
	return nil
}

func (c *converter) addDependency(intent *model.Intent, needed, condition string) error {
	target, known := c.names[needed]
	if !known {
		return fmt.Errorf("depends_on names the unknown service %s", needed)
	}
	if intent.DependsOn == nil {
		intent.DependsOn = map[string]model.Condition{}
	}
	intent.DependsOn[target] = model.ConditionStarted
	switch {
	case condition == "service_healthy" && c.checked[needed]:
		intent.DependsOn[target] = model.ConditionHealthy
	case condition == "service_healthy":
		c.note("%s: waits only for the start of %s, which has no health check now", intent.Name, target)
	case condition == "service_completed_successfully":
		c.note("%s: waits only for the start of %s and not for its end", intent.Name, target)
	}
	return nil
}

func (c *converter) container(name string, source service) (*model.Container, error) {
	workload := c.names[name]
	container := &model.Container{
		Image: source.Image, Command: source.Entrypoint, Arguments: source.Command, User: source.User, Init: source.Init,
		Isolate: true, // the containers of the stack find each other only then
	}
	if source.Build != nil {
		container.Image, container.Isolate = "", false // a build is always isolated
		container.Build = &model.Build{Dockerfile: path.Clean(cmp.Or(source.Build.Dockerfile, "Dockerfile"))}
		c.note("%s: after the apply, build it with: fk deploy %s/%s %s", workload, c.stack.Name, workload, source.Build.Context)
	}
	limits := source.Deploy.Resources.Limits
	if cpus := cmp.Or(source.CPUs, limits.CPUs); cpus != "" {
		var err error
		if container.CPUs, err = strconv.ParseFloat(cpus, 64); err != nil {
			return nil, fmt.Errorf("the cpus %q are not a number", cpus)
		}
	}
	container.MemoryBytes = defaultMemoryMiB << 20
	if limit := cmp.Or(source.MemoryLimit, limits.Memory); limit != "" {
		var err error
		if container.MemoryBytes, err = parseMemory(limit); err != nil {
			return nil, err
		}
	} else {
		c.note("%s: has no memory limit, so the manifest says %d MiB. Check it", workload, defaultMemoryMiB)
	}
	if err := c.addEnvironment(container, workload, source); err != nil {
		return nil, err
	}
	for _, mount := range source.Volumes {
		c.addMount(container, workload, mount)
	}
	for _, port := range source.Ports {
		if err := c.addPorts(container, workload, port); err != nil {
			return nil, err
		}
	}
	return container, nil
}

var badCharacters = regexp.MustCompile(`[^a-z0-9]+`)

// validName returns the first given name in the form of Firekeeper.
func validName(names ...string) string {
	for _, name := range names {
		name = strings.Trim(badCharacters.ReplaceAllString(strings.ToLower(name), "-"), "-")
		if name != "" {
			return strings.TrimRight(name[:min(len(name), 32)], "-")
		}
	}
	return ""
}
