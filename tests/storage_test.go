package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestStoragePlacement(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		base := t.TempDir()
		c.addNode(name, func(o *agent.Options) {
			o.VolumeDirectory = base
			o.StorageClass = "general"
			o.Filesystem = func(string) (string, error) { return testFilesystem, nil }
			if name == "beta" {
				o.Locations = map[string]model.StorageLocation{"cache": {Directory: root, Class: "fast", Filesystem: testFilesystem}}
			}
		})
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	text := strings.Replace(managedVolume, "node: arch", "placement: {storage: fast}", 1)
	for _, bad := range []string{"location: missing", "storage: impossible"} {
		if _, err := c.plan(c.admin, strings.Replace(text, "storage: fast", bad, 1)); err == nil {
			t.Fatal(bad)
		}
	}
	plan, err := c.plan(c.admin, text)
	if err != nil || plan.Node != "beta" {
		t.Fatalf("plan: %v, %v", plan, err)
	}
	if _, err := c.apply(c.admin, text); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	dir := filepath.Join(root, "notes", "data")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	export, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "notes"}))
	if err != nil || !strings.Contains(export.Msg.Manifest, "storage: fast") {
		t.Fatal(export, err)
	}
	if _, err := c.apply(c.admin, strings.Replace(export.Msg.Manifest, "storage: fast", "location: default", 1)); err != nil {
		t.Fatal(err)
	}
	result, err := c.admin.metrics().ListStorage(t.Context(), connect.NewRequest(&pb.ListStorageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range result.Msg.Nodes {
		if node.Node != "beta" {
			continue
		}
		if len(node.Locations) != 2 || len(node.Volumes) != 1 || node.Volumes[0].Directory != dir {
			t.Fatal(node)
		}
		return
	}
	t.Fatal("missing node")
}

func TestStorageCoverage(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.setTarget("arch", c.target)
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitForBackups(1)
	result, err := c.admin.metrics().ListStorage(t.Context(), connect.NewRequest(&pb.ListStorageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range result.Msg.Nodes {
		if node.Node != "arch" {
			continue
		}
		if len(node.Volumes) != 1 || len(node.Totals) != 2 {
			t.Fatal(node)
		}
		v := node.Volumes[0]
		if v.Volume != "data" || v.AllocatedBytes != nil || !v.SameHost || !v.SameFilesystem || v.Target != "disk" || v.Protection != "Latest backup unchecked" || v.Workloads[0] != "web" {
			t.Fatal(v)
		}
		return
	}
	t.Fatal("missing node")
}
