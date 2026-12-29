package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

var (
	// A command stands alone on a line of a code block, or between backticks.
	commandLine = regexp.MustCompile("(?m)(?:^\\s*(?:sudo )?|`)fk ([a-z][^`\\n]*)")
	flagName    = regexp.MustCompile(`(?:^|[\s\[])(--?[a-zA-Z][a-z0-9-]*)`)
)

// TestCommandsInTheGuides checks that the guides name only commands and flags that exist.
func TestCommandsInTheGuides(t *testing.T) {
	guides, err := filepath.Glob("../../docs/guide/*.md")
	if err != nil || len(guides) == 0 {
		t.Fatalf("%d guides, %v", len(guides), err)
	}
	checked := 0
	for _, path := range append(guides, "../../README.md") {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, found := range commandLine.FindAllStringSubmatch(string(content), -1) {
			checked++
			if problem := commandProblem(newRoot(), found[1]); problem != "" {
				t.Errorf("%s: fk %s: %s", filepath.Base(path), found[1], problem)
			}
		}
	}
	if checked < 100 {
		t.Errorf("only %d commands were found", checked)
	}
}

func commandProblem(root *cobra.Command, line string) string {
	line, _, _ = strings.Cut(line, " #")
	line, _, _ = strings.Cut(line, " | ")
	line, _, _ = strings.Cut(line, " -- ") // the rest is for another program
	command, rest, err := root.Find(strings.Fields(line))
	if err != nil {
		return err.Error()
	}
	if command.HasSubCommands() && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		return "there is no command " + rest[0]
	}
	command.InitDefaultHelpFlag()
	for _, flag := range flagName.FindAllStringSubmatch(line, -1) {
		name := strings.TrimLeft(flag[1], "-")
		known := command.Flag(name) != nil
		if !strings.HasPrefix(flag[1], "--") {
			known = command.Flags().ShorthandLookup(name[:1]) != nil || command.InheritedFlags().ShorthandLookup(name[:1]) != nil
		}
		if !known {
			return "there is no flag " + flag[1]
		}
	}
	return ""
}
