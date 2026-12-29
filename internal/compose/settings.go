package compose

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// MaximumSecretName is the longest name of a secret.
const MaximumSecretName = 63

var (
	secretVariable = regexp.MustCompile(`(?i)(PASS|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|ACCESS_?KEY|CREDENTIAL)`)
	secretAddress  = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]+@`)
	pageAddress    = regexp.MustCompile(`(https?)://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::([0-9]+))?(/[^\s'"|;)]*)?(?:[\s'"|;)]|$)`)
	memorySize     = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)i?b?$`)
)

func (c *converter) addEnvironment(container *model.Container, workload string, source service) error {
	values := map[string]string{}
	for _, file := range source.EnvFile {
		if c.options.ReadFile == nil {
			c.note("%s: left out the variables of the file %s", workload, file.Path)
			continue
		}
		content, err := c.options.ReadFile(file.Path)
		if errors.Is(err, fs.ErrNotExist) && file.Required != nil && !*file.Required {
			continue
		}
		if err != nil {
			return err
		}
		variables, err := c.variables.parse(string(content))
		if err != nil {
			return fmt.Errorf("%s: %w", file.Path, err)
		}
		maps.Copy(values, variables)
	}
	for name, value := range source.Environment {
		if value != nil {
			values[name] = *value
		} else if given, found := c.variables.values[name]; found {
			values[name] = given
		} else {
			c.note("%s: left out the variable %s, which has no value", workload, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if container.Environment == nil {
			container.Environment = map[string]model.Value{}
		}
		container.Environment[name] = c.value(workload, name, values[name])
	}
	return nil
}

// IsSecret reports whether the variable looks like a secret.
func IsSecret(name, text string) bool {
	secret := secretVariable.MatchString(name) && !strings.HasSuffix(name, "_FILE") && !strings.HasPrefix(text, "/")
	return text != "" && (secret || secretAddress.MatchString(text))
}

// value turns what looks like a secret into a reference. Two variables with the same value share one secret.
func (c *converter) value(workload, name, text string) model.Value {
	if !IsSecret(name, text) {
		return model.Value{Text: text}
	}
	for _, known := range slices.Sorted(maps.Keys(c.draft.Secrets)) {
		if c.draft.Secrets[known] == text {
			return model.Value{Secret: known}
		}
	}
	reference := c.secretName(workload, name)
	c.draft.Secrets[reference] = text
	return model.Value{Secret: reference}
}

// secretName returns a name that no other secret of the draft has.
func (c *converter) secretName(workload, name string) string {
	return FreeName(SecretName(c.stack.Name, workload, name), MaximumSecretName, func(name string) bool {
		_, isValue := c.draft.Secrets[name]
		return isValue || slices.Contains(slices.Collect(maps.Values(c.files)), name)
	})
}

// SecretName returns the name of the secret for a variable or a file of a workload.
func SecretName(stack, workload, name string) string {
	joined := stack + "-" + workload + "-" + strings.Trim(badCharacters.ReplaceAllString(strings.ToLower(name), "-"), "-")
	return strings.TrimRight(joined[:min(len(joined), MaximumSecretName)], "-")
}

func (c *converter) addMount(container *model.Container, workload string, source mount) {
	target := path.Clean(source.Target)
	outside := func(prefix string) bool {
		return source.Source == prefix || strings.HasPrefix(source.Source, prefix+"/")
	}
	switch {
	case source.Type == "tmpfs":
		c.note("%s: left out the temporary directory %s", workload, target)
		return
	case slices.ContainsFunc([]string{"/var/run", "/run", "/dev", "/proc", "/sys", "/etc/localtime", "/etc/timezone"}, outside):
		c.note("%s: left out %s, because it belongs to the host", workload, source.Source)
		return
	case source.Type == "bind" && path.Ext(path.Base(source.Source)) != "" && !strings.HasPrefix(path.Base(source.Source), "."):
		file := path.Clean(source.Source)
		if c.files[file] == "" {
			c.files[file] = c.secretName(workload, path.Base(file))
			c.note("%s: a volume holds no single file. Save it as a secret first: fk secret set %s < %s", workload, c.files[file], source.Source)
		}
		container.Mounts = append(container.Mounts, model.Mount{Secret: c.files[file], Path: target, ReadOnly: true})
		return
	case source.Type != "bind" && source.Type != "volume" && source.Type != "":
		c.note("%s: left out %s, because it is a mount of the type %s", workload, target, source.Type)
		return
	}
	name := c.volume(workload, target, source)
	container.Mounts = append(container.Mounts, model.Mount{Volume: name, Path: target, ReadOnly: source.ReadOnly})
	c.nameRest(workload+": the volume "+name, source.Rest)
}

// volume returns the name of the volume for a mount. The services that share a directory share its volume too.
func (c *converter) volume(workload, target string, source mount) string {
	place, wanted := source.Source, source.Source
	switch {
	case place == "":
		place, wanted = workload+":"+target, workload+"-"+path.Base(target) // compose gives each one a volume of its own
	case source.Type == "bind":
		place, wanted = path.Clean(place), workload+"-"+path.Base(target)
		if !strings.HasPrefix(place, "/") && !strings.HasPrefix(place, "~") {
			place = "./" + place // so it differs from the name of a volume
		}
	}
	name, known := c.volumes[place]
	if !known {
		name = FreeName(validName(wanted), maximumName, func(name string) bool {
			return slices.ContainsFunc(c.stack.Volumes, func(volume model.Volume) bool { return volume.Name == name })
		})
		c.volumes[place] = name
		c.stack.Volumes = append(c.stack.Volumes, model.Volume{Name: name, Managed: true})
	}
	if source.Type == "bind" {
		c.note("%s: the volume %s takes the place of the directory %s", workload, name, source.Source)
	}
	return name
}

// FreeName adds a number to a name that is in use.
func FreeName(base string, maximum int, used func(name string) bool) string {
	name := base
	for number := 2; used(name); number++ {
		suffix := fmt.Sprintf("-%d", number)
		name = strings.TrimRight(base[:min(len(base), maximum-len(suffix))], "-") + suffix
	}
	return name
}

func (c *converter) addPorts(container *model.Container, workload string, source port) error {
	targets, err := parseRange(source.Target)
	if err != nil {
		return err
	}
	published := targets
	if source.Published != "" {
		if published, err = parseRange(source.Published); err != nil {
			return err
		}
	} else {
		c.note("%s: the port %s had a random number on the host. Now it has the same one", workload, source.Target)
	}
	if len(published) != len(targets) {
		return fmt.Errorf("the ports %s and %s have different lengths", source.Published, source.Target)
	}
	protocol := source.Protocol
	if protocol == "" {
		protocol = "tcp"
	}
	for index, target := range targets {
		container.Ports = append(container.Ports, model.Port{
			Container: target, Host: published[index], Protocol: protocol, LAN: source.HostIP != "127.0.0.1" && source.HostIP != "::1" && source.HostIP != "localhost",
		})
	}
	return nil
}

func parseRange(text string) (ports []uint16, err error) {
	first, last, isRange := strings.Cut(text, "-")
	if !isRange {
		last = first
	}
	from, err := strconv.ParseUint(first, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("the port %q is not a number", text)
	}
	to, err := strconv.ParseUint(last, 10, 16)
	if err != nil || to < from || to-from >= 64 {
		return nil, fmt.Errorf("the ports %q are no range of at most 64 numbers", text)
	}
	for number := from; number <= to; number++ {
		ports = append(ports, uint16(number))
	}
	return ports, nil
}

// parseMemory reads a size such as 512m or 1.5g and rounds it up to a whole MiB.
func parseMemory(text string) (int64, error) {
	parts := memorySize.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if parts == nil {
		return 0, fmt.Errorf("the memory %q is not a size such as 512m", text)
	}
	number, err := strconv.ParseFloat(parts[1], 64)
	bytes := number * float64(int64(1)<<map[string]int{"": 0, "k": 10, "m": 20, "g": 30, "t": 40}[parts[2]])
	if err != nil || bytes <= 0 || bytes > 1<<50 {
		return 0, fmt.Errorf("the memory %q is out of range", text)
	}
	return int64(math.Ceil(bytes/(1<<20))) << 20, nil
}

// healthOf returns the check of a page, or nil for any other command.
func healthOf(source healthcheck) *model.HealthCheck {
	health := PageCheck(string(source.Test))
	if source.Disable || health == nil {
		return nil
	}
	health.Interval, health.Timeout = durationOr(source.Interval, 30*time.Second), durationOr(source.Timeout, 30*time.Second)
	if source.Retries > 0 {
		health.Failures = source.Retries
	}
	return health
}

// PageCheck returns the check of the page that a command asks for, or nil for any other command.
func PageCheck(command string) *model.HealthCheck {
	parts := pageAddress.FindStringSubmatch(command)
	if parts == nil || parts[1] == "https" {
		return nil
	}
	port, err := strconv.ParseUint(parts[2], 10, 16)
	if err != nil {
		port = 80
	}
	page := parts[3]
	if page == "" {
		page = "/"
	}
	return &model.HealthCheck{
		Kind: model.HealthHTTP, Port: uint16(port), Path: page, Interval: model.Duration(30 * time.Second), Timeout: model.Duration(30 * time.Second), Failures: 3,
	}
}

func durationOr(text string, otherwise time.Duration) model.Duration {
	if parsed, err := time.ParseDuration(text); err == nil && parsed > 0 {
		return model.Duration(parsed)
	}
	return model.Duration(otherwise)
}
