// Package tests holds the tests that cover more than one package.
package tests

import (
	"os/exec"
	"strings"
	"testing"
)

const module = "github.com/kodykebab/firekeeper/internal/"

func dependencies(t *testing.T, pattern string) []string {
	t.Helper()
	output, err := exec.Command("go", "list", "-deps", module+pattern).Output()
	if err != nil {
		t.Fatalf("go list %s: %v", pattern, err)
	}
	return strings.Fields(string(output))
}

// TestPurePackages keeps decisions free of I/O.
func TestPurePackages(t *testing.T) {
	for _, pattern := range []string{"model", "manifest", "planner"} {
		for _, dependency := range dependencies(t, pattern) {
			switch {
			case dependency == "net", dependency == "database/sql", dependency == "os/exec",
				strings.HasPrefix(dependency, module+"runtime"), strings.HasPrefix(dependency, module+"sqlite"):
				t.Errorf("%s must not import %s", pattern, dependency)
			}
		}
	}
}
