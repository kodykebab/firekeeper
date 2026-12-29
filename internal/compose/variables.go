package compose

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// reference is $$, $NAME, ${NAME} or ${NAME:-default} and its relatives.
var reference = regexp.MustCompile(`\$(?:(\$)|([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])((?:[^{}]|\$\{(?:[^{}]|\$\{[^{}]*\})*\})*))?\})`)

// variables fills the references in a compose file and remembers which names it found, with and without a value.
type variables struct {
	values  map[string]string
	used    map[string]bool
	missing map[string]bool
}

// ReadVariables reads the text of an .env file. Missing are the names of references without a value.
func ReadVariables(text string) (values map[string]string, missing []string, err error) {
	reader := variables{used: map[string]bool{}, missing: map[string]bool{}}
	values, err = reader.parse(text)
	return values, slices.Sorted(maps.Keys(reader.missing)), err
}

// fill replaces the references in all values below the node. Keys have none.
func (v variables) fill(node *yaml.Node) {
	if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "$") {
		node.Value = v.expand(node.Value)
		if node.Style == 0 && node.Value != "" {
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

// escapes are the ones in double quotes. The reference $$ stands for a dollar sign.
var escapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$$`, `\n`, "\n", `\r`, "\r", `\t`, "\t")

const spaces = " \t\r"

// parse reads an .env file as compose does. A reference finds the values that v has and the earlier ones of the file.
func (v variables) parse(text string) (map[string]string, error) {
	values, known := map[string]string{}, variables{values: map[string]string{}, used: v.used, missing: v.missing}
	maps.Copy(known.values, v.values)
	for rest := text; rest != ""; {
		line, after, _ := strings.Cut(rest, "\n")
		statement := strings.TrimPrefix(strings.Trim(line, spaces), "export ")
		if statement == "" || statement[0] == '#' {
			rest = after
			continue
		}
		name, _, given := strings.Cut(strings.Replace(statement, ":", "=", 1), "=")
		name = strings.Trim(name, spaces)
		number := func() int { return 1 + strings.Count(text[:len(text)-len(rest)], "\n") }
		if name == "" || strings.ContainsAny(name, spaces) {
			return nil, fmt.Errorf("line %d is not NAME=value", number())
		}
		value, outside := v.values[name]
		if given {
			var err error
			if value, after, err = known.read(rest[strings.IndexAny(rest, "=:")+1:]); err != nil {
				return nil, fmt.Errorf("line %d %w", number(), err)
			}
		} else if !outside {
			v.missing[name] = true
		}
		if given || outside {
			values[name] = value
		}
		if given && !outside {
			known.values[name] = value
		}
		rest = after
	}
	return values, nil
}

// read returns the value at the start of the text, and what follows its line. A value in quotes can have more lines.
func (v variables) read(text string) (value, after string, err error) {
	text = strings.TrimLeft(text, spaces)
	if text == "" || text[0] != '"' && text[0] != '\'' {
		value, after, _ = strings.Cut(text, "\n")
		value, _, _ = strings.Cut(value, " #")
		return v.expand(strings.TrimRight(value, spaces)), after, nil
	}
	length := quotedLength(text)
	if length < 0 {
		return "", "", errors.New("has quotes without an end")
	}
	rest, after, _ := strings.Cut(text[length:], "\n")
	if rest = strings.Trim(rest, spaces); rest != "" && rest[0] != '#' {
		return "", "", errors.New("has text after the quotes")
	}
	value = text[1 : length-1]
	if text[0] == '\'' {
		return strings.ReplaceAll(value, `\'`, "'"), after, nil
	}
	return v.expand(escapes.Replace(value)), after, nil
}

// quotedLength returns the length of the quoted part at the start, or -1 when it has no end.
func quotedLength(text string) int {
	for index := 1; index < len(text); index++ {
		switch text[index] {
		case '\\':
			index++
		case text[0]:
			return index + 1
		}
	}
	return -1
}
