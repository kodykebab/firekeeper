package tests

import (
	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"testing"
)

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
