package compose

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// file is the part of a compose file that has a meaning for Firekeeper. Rest keeps every other key, so that the draft can
// name it.
type file struct {
	Name     string                          `yaml:"name"`
	Version  string                          `yaml:"version"`
	Services map[string]service              `yaml:"services"`
	Volumes  map[string]map[string]yaml.Node `yaml:"volumes"`
	Rest     map[string]yaml.Node            `yaml:",inline"`
}

type service struct {
	Image       string               `yaml:"image"`
	Build       *build               `yaml:"build"`
	Entrypoint  words                `yaml:"entrypoint"`
	Command     words                `yaml:"command"`
	Environment environment          `yaml:"environment"`
	EnvFile     envFiles             `yaml:"env_file"`
	Volumes     []mount              `yaml:"volumes"`
	Ports       []port               `yaml:"ports"`
	DependsOn   dependencies         `yaml:"depends_on"`
	Healthcheck *healthcheck         `yaml:"healthcheck"`
	Restart     string               `yaml:"restart"`
	MemoryLimit string               `yaml:"mem_limit"`
	CPUs        string               `yaml:"cpus"`
	Deploy      deploy               `yaml:"deploy"`
	User        string               `yaml:"user"`
	Init        bool                 `yaml:"init"`
	StopTimeout string               `yaml:"stop_grace_period"`
	Rest        map[string]yaml.Node `yaml:",inline"`
}

type deploy struct {
	Resources struct {
		Limits struct {
			Memory string               `yaml:"memory"`
			CPUs   string               `yaml:"cpus"`
			Rest   map[string]yaml.Node `yaml:",inline"`
		} `yaml:"limits"`
		Rest map[string]yaml.Node `yaml:",inline"`
	} `yaml:"resources"`
	Rest map[string]yaml.Node `yaml:",inline"`
}

type build struct {
	Context    string               `yaml:"context"`
	Dockerfile string               `yaml:"dockerfile"`
	Rest       map[string]yaml.Node `yaml:",inline"`
}

func (b *build) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		b.Context = node.Value
		return nil
	}
	type plain build
	return node.Decode((*plain)(b))
}

// words is a program with its arguments, as a list or as a line of a shell.
type words []string

func (w *words) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return node.Decode((*[]string)(w))
	}
	split, err := splitWords(node.Value)
	*w = split
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	return nil
}

// splitWords follows the quotes of a shell, and nothing else of it.
func splitWords(line string) (words []string, err error) {
	var word strings.Builder
	var quote rune
	inside, escaped := false, false
	for _, letter := range line {
		switch {
		case escaped:
			word.WriteRune(letter)
			escaped = false
		case letter == '\\' && quote != '\'':
			escaped, inside = true, true
		case quote != 0 && letter == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(letter)
		case letter == '\'' || letter == '"':
			quote, inside = letter, true
		case strings.ContainsRune(" \t\r\n", letter):
			if inside {
				words = append(words, word.String())
				word.Reset()
				inside = false
			}
		default:
			word.WriteRune(letter)
			inside = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("the quotes in %q have no end", line)
	}
	if inside {
		words = append(words, word.String())
	}
	return words, nil
}

// environment is a mapping, or a list of NAME=value. A name without a value takes it from the shell of the user.
type environment map[string]*string

func (e *environment) UnmarshalYAML(node *yaml.Node) error {
	*e = environment{}
	if node.Kind == yaml.MappingNode {
		return node.Decode((*map[string]*string)(e))
	}
	var list []string
	if err := node.Decode(&list); err != nil {
		return err
	}
	for _, entry := range list {
		name, value, given := strings.Cut(entry, "=")
		(*e)[name] = nil
		if given {
			(*e)[name] = &value
		}
	}
	return nil
}

type envFiles []envFile

type envFile struct {
	Path     string `yaml:"path"`
	Required *bool  `yaml:"required"`
}

func (f *envFiles) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*f = envFiles{{Path: node.Value}}
		return nil
	}
	for _, entry := range node.Content {
		var long envFile
		if entry.Kind == yaml.ScalarNode {
			long.Path = entry.Value
		} else if err := entry.Decode(&long); err != nil {
			return err
		}
		*f = append(*f, long)
	}
	return nil
}

type mount struct {
	Type     string               `yaml:"type"`
	Source   string               `yaml:"source"`
	Target   string               `yaml:"target"`
	ReadOnly bool                 `yaml:"read_only"`
	Rest     map[string]yaml.Node `yaml:",inline"`
}

func (m *mount) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		type plain mount
		return node.Decode((*plain)(m))
	}
	parts := strings.Split(node.Value, ":")
	switch len(parts) {
	case 1:
		m.Target = parts[0]
	case 2, 3:
		m.Source, m.Target = parts[0], parts[1]
		m.ReadOnly = len(parts) == 3 && slices.Contains(strings.Split(parts[2], ","), "ro")
	default:
		return fmt.Errorf("line %d: the volume %q has too many parts", node.Line, node.Value)
	}
	m.Type = "volume"
	if strings.HasPrefix(m.Source, "/") || strings.HasPrefix(m.Source, ".") || strings.HasPrefix(m.Source, "~") {
		m.Type = "bind"
	}
	return nil
}

type port struct {
	Target    string `yaml:"target"`
	Published string `yaml:"published"`
	HostIP    string `yaml:"host_ip"`
	Protocol  string `yaml:"protocol"`
}

func (p *port) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		type plain port
		return node.Decode((*plain)(p))
	}
	text, protocol, _ := strings.Cut(node.Value, "/")
	p.Protocol = protocol
	last := strings.LastIndex(text, ":")
	p.Target = text[last+1:]
	if last < 0 {
		return nil
	}
	text = text[:last]
	p.Published = text
	if last := strings.LastIndex(text, ":"); last >= 0 {
		p.HostIP, p.Published = strings.Trim(text[:last], "[]"), text[last+1:]
	}
	return nil
}

type dependencies map[string]dependency

type dependency struct {
	Condition string               `yaml:"condition"`
	Required  *bool                `yaml:"required"`
	Rest      map[string]yaml.Node `yaml:",inline"`
}

func (d *dependencies) UnmarshalYAML(node *yaml.Node) error {
	*d = dependencies{}
	if node.Kind == yaml.SequenceNode {
		for _, entry := range node.Content {
			(*d)[entry.Value] = dependency{Condition: "service_started"}
		}
		return nil
	}
	return node.Decode((*map[string]dependency)(d))
}

type healthcheck struct {
	Test     test                 `yaml:"test"`
	Interval string               `yaml:"interval"`
	Timeout  string               `yaml:"timeout"`
	Retries  int                  `yaml:"retries"`
	Disable  bool                 `yaml:"disable"`
	Rest     map[string]yaml.Node `yaml:",inline"`
}

// test is the command of a health check as one line.
type test string

func (t *test) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*t = test(node.Value)
		return nil
	}
	var list []string
	err := node.Decode(&list)
	*t = test(strings.Join(list, " "))
	return err
}
