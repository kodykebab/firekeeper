package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const managedVolume = `apiVersion: firekeeper/v1
kind: Stack
name: notes
node: arch
volumes:
  data: {}
workloads:
  web:
    container:
      image: docker.io/library/web:1
      memory: 64Mi
      mounts:
        - { volume: data, path: /data }
`

// TestManagedVolume applies a stack whose manifest names no directory.
func TestManagedVolume(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	root := t.TempDir()
	c.addNode("old")
	c.addNode("arch", func(options *agent.Options) {
		options.VolumeDirectory = root
		options.Filesystem = func(string) (string, error) { return testFilesystem, nil }
	})
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)

	_, err := c.apply(c.admin, strings.Replace(managedVolume, "node: arch", "node: old", 1))
	wantCode(t, "a node without a place for volumes", err, connect.CodeInvalidArgument)
	if _, err := c.apply(c.admin, managedVolume); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	directory := filepath.Join(root, "notes", "data")
	if _, err := os.Stat(directory); err != nil {
		t.Errorf("the agent did not create the volume: %v", err)
	}
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "notes"}))
	if err != nil || !strings.Contains(exported.Msg.GetManifest(), "data: {}") {
		t.Fatalf("the exported manifest: %v, %v", exported, err)
	}
	plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: exported.Msg.GetManifest()}))
	if err != nil || plan.Msg.GetStacks()[0].GetWorkloads()[0].GetChange() != pb.PlannedChange_PLANNED_CHANGE_NONE {
		t.Errorf("the exported manifest changes the stack: %v, %v", plan, err)
	}

	explicit := strings.Replace(managedVolume, "data: {}", "data: { directory: "+directory+", filesystem: "+testFilesystem+" }", 1)
	if _, err := c.apply(c.admin, explicit); err != nil {
		t.Fatal(err)
	}
	_, err = c.apply(c.admin, managedVolume)
	wantCode(t, "a volume that forgets its directory", err, connect.CodeInvalidArgument)
}
