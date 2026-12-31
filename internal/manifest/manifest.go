// Package manifest reads stack manifests. It does no I/O beyond the given reader.
package manifest

import (
	_ "embed"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Schema is the JSON Schema of the manifest format.
//
//go:embed schema.json
var Schema []byte

// Names that every manifest starts with.
const (
	APIVersion = "firekeeper/v1"
	Kind       = "Stack"
)

// Stack is one checked manifest document.
type Stack struct {
	Placement model.Placement
	Name      string
	Node      string
	Volumes   []model.Volume
	Workloads []Workload
	// Backup is nil for a stack without backups.
	Backup *model.BackupPolicy
	Links  []model.Link
	// Previews is how many open pull requests get a copy of the stack.
	Previews int
	// ReplaceOnUnreachable lets another node run a second copy when the node of the stack is lost.
	ReplaceOnUnreachable bool
}

// Workload is one workload of a stack. Its intent has no identity and no generation yet.
type Workload struct {
	Intent model.Intent
	// StateSet is false when the manifest leaves the desired state as it is.
	StateSet bool
}

// Parse reads all stacks of a file.
func Parse(reader io.Reader) ([]Stack, error) {
	decoder := yaml.NewDecoder(reader)
	decoder.KnownFields(true)
	var stacks []Stack
	names := map[string]bool{}
	for {
		var file document
		err := decoder.Decode(&file)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		stack, err := file.stack()
		if err != nil {
			return nil, fmt.Errorf("stack %q: %w", file.Name, err)
		}
		if names[stack.Name] {
			return nil, fmt.Errorf("stack %q appears twice", stack.Name)
		}
		names[stack.Name] = true
		stacks = append(stacks, stack)
	}
	if len(stacks) == 0 {
		return nil, errors.New("the file contains no stack")
	}
	return stacks, nil
}
