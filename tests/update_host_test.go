package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostRegistryUpdate crosses the registry, backup and runtime boundaries with one approved image.
func TestHostRegistryUpdate(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_REGISTRY") != "1" {
		t.Skip("set FIREKEEPER_TEST_REGISTRY=1 to check Docker Hub")
	}
	h := newHost(t)
	h.setBackupTarget()
	volumes, data := h.volume()
	const current = "docker.io/library/busybox:1.36"
	script := "set -e; test -e /data/marker || echo original > /data/marker; trap 'exit 0' TERM; while :; do sleep 0.2; done"
	workload := strings.Replace(shell("web", script, ", mounts: [{ volume: data, path: /data }]"), busybox, current, 1)
	h.applyWorkloads("backup: { target: disk, check: false }\n"+volumes, workload)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	first := h.waitForBackup()
	marker := filepath.Join(data, "marker")
	h.waitFor("the first write", func() bool { b, err := os.ReadFile(marker); return err == nil && string(b) == "original\n" })
	if err := os.WriteFile(marker, []byte("before approval\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checked, err := h.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: h.name, Workload: "web", Current: current}))
	if err != nil {
		t.Fatal(err)
	}
	image := checked.Msg.Image
	if image.Problem != "" || !strings.HasPrefix(image.Candidate, "docker.io/library/busybox:1.") || !strings.Contains(image.Candidate, "@sha256:") {
		t.Fatal(image)
	}
	offer := h.update()
	if offer.Stateless || offer.Images["web"] != image.Candidate {
		t.Fatal(offer)
	}
	request := schedule(offer, time.Now().Add(8*time.Second))
	if _, err := h.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(request)); err != nil {
		t.Fatal(err)
	}
	h.cluster.stop()
	h.startController()
	h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	h.waitUntil("the scheduled update", time.Now().Add(3*time.Minute), func() bool {
		u := h.update()
		if u.State == pb.UpdateState_UPDATE_STATE_FAILED {
			t.Fatal(u)
		}
		return u.State == pb.UpdateState_UPDATE_STATE_SUCCEEDED
	})
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	latest := h.backupState().Backups[0]
	if latest.Id == first.Id || h.only().Image != image.Candidate {
		t.Fatalf("point %s, image %s", latest.Id, h.only().Image)
	}
	c := &backupCluster{cluster: h.cluster}
	backup, err := c.download(t.Context(), h.admin, h.name, latest.Id, "data/marker")
	if err != nil || string(backup) != "before approval\n" {
		t.Fatalf("backup: %q %v", backup, err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != string(backup) {
		t.Fatalf("live data: %q %v", b, err)
	}
}
