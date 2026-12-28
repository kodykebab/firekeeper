package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kodykebab/firekeeper/internal/compose"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func importCommand() *cobra.Command {
	var options compose.Options
	var output string
	var yes bool
	command := &cobra.Command{
		Use: "import COMPOSE_FILE --node NODE", Short: "Write a manifest from a compose file", Args: arguments(1, 1),
		Long: "Write a manifest from a compose file.\n\nThe command starts nothing. It lists each setting that it leaves out, and saves passwords as secrets when you agree.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if options.Node == "" {
				return usageError("name the node of the stack with --node")
			}
			draft, err := draftImport(given[0], options)
			if err != nil {
				return err
			}
			if output == "" {
				output = strings.TrimSuffix(filepath.Base(given[0]), filepath.Ext(given[0])) + ".firekeeper.yaml"
			}
			if _, err := os.Stat(output); err == nil {
				return usageError("the file %s exists already. Choose another one with --output", output)
			}
			for _, note := range draft.Notes {
				fmt.Println("- " + note)
			}
			if err := c.saveImported(command, draft.Secrets, yes); err != nil {
				return err
			}
			if err := writeNew(output, draft.Manifest); err != nil {
				return err
			}
			fmt.Printf("Read %s, and then run: fk apply -f %s\n", output, output)
			return nil
		}),
	}
	command.Flags().StringVar(&options.Node, "node", "", "node that runs the stack")
	command.Flags().StringVar(&options.Name, "stack", "", "name of the stack (default: the name in the file, or its directory)")
	command.Flags().StringVarP(&output, "output", "o", "", "the new file (default: NAME.firekeeper.yaml)")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "save the secrets without a question")
	return command
}

// draftImport reads the compose file and what belongs to it, as compose does.
func draftImport(path string, options compose.Options) (compose.Draft, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return compose.Draft{}, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return compose.Draft{}, err
	}
	directory := filepath.Dir(absolute)
	options.ReadFile = func(name string) ([]byte, error) {
		if !filepath.IsAbs(name) {
			name = filepath.Join(directory, name)
		}
		return os.ReadFile(name)
	}
	if options.Variables, err = composeVariables(options); err != nil {
		return compose.Draft{}, err
	}
	options.Directory = filepath.Base(directory)
	return compose.Convert(text, options)
}

// composeVariables returns the values of .env. Those of the shell win.
func composeVariables(options compose.Options) (map[string]string, error) {
	values := map[string]string{}
	content, err := options.ReadFile(".env")
	if err == nil {
		values, err = compose.ParseVariables(string(content))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf(".env: %w", err)
	}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	return values, nil
}

// writeNew never replaces a file, because the user can have changed the last draft.
func writeNew(path, text string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}

func (c *client) saveImported(command *cobra.Command, secrets map[string]string, yes bool) error {
	if len(secrets) == 0 {
		return nil
	}
	response, err := read(command.Context(), c.secrets.List, &pb.SecretServiceListRequest{})
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(secrets))
	for _, saved := range response.GetSecrets() {
		if slices.Contains(names, saved.GetName()) {
			fmt.Printf("The secret %s exists already and keeps its value.\n", saved.GetName())
			names = slices.DeleteFunc(names, func(name string) bool { return name == saved.GetName() })
		}
	}
	if len(names) == 0 {
		return nil
	}
	fmt.Printf("These values look like secrets: %s\n", strings.Join(names, ", "))
	if err := confirm("Save them now? The manifest contains only their names.", yes); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := change(command.Context(), c, c.secrets.Set, &pb.SetRequest{Name: name, Value: []byte(secrets[name])}); err != nil {
			return err
		}
	}
	return nil
}
