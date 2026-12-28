package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestImportCommand turns a compose file with its .env into a running stack.
func TestImportCommand(t *testing.T) {
	c := newCluster(t)
	c.addNodeWithVolumes("arch")
	line, directory := c.commandLine(pb.Role_ROLE_ADMIN), t.TempDir()
	for name, text := range map[string]string{
		"compose.yaml": "name: shop\nservices:\n  db:\n    image: postgres:$VERSION\n    restart: always\n    environment: { POSTGRES_PASSWORD: \"$PASSWORD\" }\n    volumes: [ data:/data ]\n    labels: { a: b }\n",
		".env":         "VERSION=17\nPASSWORD=hunter2\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(directory, "shop.yaml")
	run := func(arguments ...string) (string, error) {
		output, err := line.command(arguments...).CombinedOutput()
		return string(output), err
	}
	if output, err := run("import", filepath.Join(directory, "compose.yaml"), "--node", "arch", "-o", file); err == nil || !strings.Contains(output, "nothing changed") {
		t.Errorf("without an answer: %v, %s", err, output)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a refused import wrote the file")
	}
	output, err := run("import", filepath.Join(directory, "compose.yaml"), "--node", "arch", "-o", file, "--yes")
	if err != nil || !strings.Contains(output, "db: left out labels") || strings.Contains(output, "hunter2") {
		t.Fatalf("the import: %v, %s", err, output)
	}
	if output, err := run("import", filepath.Join(directory, "compose.yaml"), "--node", "arch", "-o", file, "--yes"); err == nil || !strings.Contains(output, "exists already") {
		t.Errorf("a second import: %v, %s", err, output)
	}
	if output, err := run("apply", "-f", file, "--yes"); err != nil {
		t.Fatalf("the apply: %v, %s", err, output)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	if image := c.workload("shop").GetImage(); image != "docker.io/library/postgres:17" {
		t.Errorf("the image is %s", image)
	}
}
