package compose

import (
	"fmt"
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

var (
	secretVariable = regexp.MustCompile(`(?i)(PASS|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|ACCESS_?KEY|CREDENTIAL)`)
	secretAddress  = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]+@`)
	pageAddress    = regexp.MustCompile(`(https?)://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::([0-9]+))?(/[^\s'"|;]*)?`)
	memorySize     = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)i?b?$`)
)

func (c *converter) addEnvironment(container *model.Container, workload string, source service) error {
	values := map[string]string{}
	for _, name := range source.EnvFile {
		if c.options.ReadFile == nil {
			c.note("%s: left out the variables of the file %s", workload, name)
			continue
		}
		content, err := c.options.ReadFile(name)
		if err != nil {
			return err
		}
		variables, err := ParseVariables(string(content))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		maps.Copy(values, variables)
	}
	for name, value := range source.Environment {
		if value != nil {
			values[name] = *value
		} else if given, found := c.options.Variables[name]; found {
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
	reference := SecretName(c.stack.Name, workload, name)
	c.draft.Secrets[reference] = text
	return model.Value{Secret: reference}
}

// SecretName returns the name of the secret for a variable or a file of a workload.
func SecretName(stack, workload, name string) string {
	joined := stack + "-" + workload + "-" + strings.Trim(badCharacters.ReplaceAllString(strings.ToLower(name), "-"), "-")
	return strings.TrimRight(joined[:min(len(joined), 63)], "-")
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
		name := SecretName(c.stack.Name, workload, path.Base(source.Source))
		container.Mounts = append(container.Mounts, model.Mount{Secret: name, Path: target, ReadOnly: true})
		c.note("%s: a volume holds no single file. Save it as a secret first: fk secret set %s < %s", workload, name, source.Source)
		return
	}
	name := validName(source.Source)
	if source.Type == "bind" || source.Source == "" {
		name = validName(workload + "-" + path.Base(target))
	}
	if source.Type == "bind" {
		c.note("%s: the volume %s takes the place of the directory %s", workload, name, source.Source)
	}
	if !slices.ContainsFunc(c.stack.Volumes, func(volume model.Volume) bool { return volume.Name == name }) {
		c.stack.Volumes = append(c.stack.Volumes, model.Volume{Name: name, Managed: true})
	}
	container.Mounts = append(container.Mounts, model.Mount{Volume: name, Path: target, ReadOnly: source.ReadOnly})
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
