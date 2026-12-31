package tests

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	"github.com/kodykebab/firekeeper/internal/catalog"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostCatalog installs real apps. FIREKEEPER_TEST_APPS names them, such as postgres,memos.
func TestHostCatalog(t *testing.T) {
	names := os.Getenv("FIREKEEPER_TEST_APPS")
	if names == "" {
		t.Skip("FIREKEEPER_TEST_APPS is not set")
	}
	for name := range strings.SplitSeq(names, ",") {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.name = name
			h.checkApp()
		})
	}
}

// checkApp installs an app, backs it up, restores it, puts it to sleep and wakes it.
func (h *host) checkApp() {
	h.setBackupTarget()
	request := &pb.CatalogServiceDraftRequest{App: h.name, Node: "arch", BackupTarget: "disk"}
	page := h.page()
	if page != nil {
		request.Host = h.name + ".local"
	}
	draft := h.installApp(request)
	h.waitForApp("the first start")
	if len(h.stack(h.name).GetVolumes()) > 0 {
		// The first scheduled backup can precede the first start.
		initial := h.waitForBackup()
		snapshot, err := h.admin.backups().StartBackup(h.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: h.name}))
		if err != nil {
			h.Fatal(err)
		}
		if problem := h.requestEnd(snapshot.Msg.RequestId); problem != "" {
			h.Fatal(problem)
		}
		latest := h.backupState().GetBackups()[0]
		if latest.Id == initial.Id {
			h.Fatal("the initialized app has no new recovery point")
		}

		if problem := h.requestEnd(h.startCheck()); problem != "" {
			h.Errorf("the check of the backup: %s", problem)
		}
		h.restoreApp(latest.Id)
	}

	if text := strings.ReplaceAll(draft.GetManifest(), "freeze_after: 15m", "freeze_after: 10s"); text != draft.GetManifest() {
		if _, err := h.apply(h.admin, text); err != nil {
			h.Fatal(err)
		}
		id := h.only().GetId()
		h.waitUntil("the app sleeps", time.Now().Add(4*time.Minute), func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
		if answer, err := h.getAt(h.Context(), id, uint32(page.Port)); err != nil {
			h.Errorf("the app does not answer after its sleep: %q, %v", answer, err)
		}
	}
}

func (h *host) restoreApp(id string) {
	h.Helper()
	restore, err := h.admin.backups().RestoreBackup(h.Context(), connect.NewRequest(&pb.RestoreBackupRequest{
		Change: change(), Stack: h.name, BackupId: id,
	}))
	if err != nil {
		h.Fatal(err)
	}
	if problem := h.requestEnd(restore.Msg.GetRequestId()); problem != "" {
		h.Fatal(problem)
	}
	h.waitForApp("the start after a restore")
}

func (h *host) setBackupTarget() {
	h.Helper()
	target := h.directoryFor("target")
	uuid, err := volume.Create(target)
	if err != nil {
		h.Fatal(err)
	}
	if _, err := h.admin.backups().SetBackupTarget(h.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: "arch", Directory: target, FilesystemUuid: uuid}},
	}})); err != nil {
		h.Fatal(err)
	}
}

// page returns what a browser opens, or nil for a database.
func (h *host) page() *catalog.Page {
	h.Helper()
	apps, err := catalog.Apps()
	if err != nil {
		h.Fatal(err)
	}
	index := slices.IndexFunc(apps, func(app catalog.App) bool { return app.Name == h.name })
	if index < 0 {
		h.Fatalf("the catalog has no app %s", h.name)
	}
	return apps[index].Page
}

func (h *host) waitForApp(what string) {
	h.Helper()
	h.waitUntil(what, time.Now().Add(4*time.Minute), func() bool {
		for _, workload := range h.stack(h.name).GetWorkloads() {
			if workload.GetSummary() != pb.Summary_SUMMARY_RUNNING || workload.GetStatus().GetHealth() != pb.Health_HEALTH_HEALTHY {
				return false
			}
		}
		return true
	})
}
