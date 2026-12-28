package compose

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// reference is $$, $NAME, ${NAME} or ${NAME:-default} and its relatives.
var reference = regexp.MustCompile(`\$(?:(\$)|([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])((?:[^{}]|\$\{[^{}]*\})*))?\})`)

// variables fills the references in a compose file and remembers which names it found, with and without a value.
type variables struct {
	values  map[string]string
	used    map[string]bool
	missing map[string]bool
}

// fill replaces the references in all values below the node. Keys have none.
func (v variables) fill(node *yaml.Node) {
	if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "$") {
		node.Value = v.expand(node.Value)
		if node.Style == 0 {
			node.Tag = "" // ${PORT} can become a number
		}
		return
	}
	for index, child := range node.Content {
		if node.Kind != yaml.MappingNode || index%2 == 1 {
			v.fill(child)
		}
	}
}

func (v variables) expand(text string) string {
	return reference.ReplaceAllStringFunc(text, func(found string) string {
		parts := reference.FindStringSubmatch(found)
		if parts[1] != "" {
			return "$"
		}
		name, operator, word := parts[2]+parts[3], parts[4], parts[5]
		value, set := v.values[name]
		v.used[name] = true
		if strings.HasPrefix(operator, ":") {
			set = set && value != ""
		}
		switch strings.TrimPrefix(operator, ":") {
		case "+":
			if set {
				return v.expand(word)
			}
			return ""
		case "-":
			if !set {
				return v.expand(word)
			}
		default:
			if !set {
				v.missing[name] = true
			}
		}
		return value
	})
}

// ParseVariables reads the lines of an .env file.
func ParseVariables(text string) (map[string]string, error) {
	values := map[string]string{}
	for number, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("line %d is not NAME=value", number+1)
		}
		values[strings.TrimSpace(name)] = unquote(strings.TrimSpace(value))
	}
	return values, nil
}

func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
		if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
			return value[1 : end+1]
		}
	}
	value, _, _ = strings.Cut(value, " #")
	return strings.TrimSpace(value)
}
