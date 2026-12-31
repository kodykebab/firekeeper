package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func schedule(u *pb.AppUpdate, at time.Time) *pb.StartUpdateRequest {
	return &pb.StartUpdateRequest{Change: change(), Stack: u.Stack, App: u.App, To: u.To, Images: u.Images, Revision: u.Revision, Starts: timestamppb.New(at), Ends: timestamppb.New(at.Add(time.Hour))}
}

func TestUpdateWindow(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	if _, err := c.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture})); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	request := schedule(c.update(), now.Add(time.Hour))
	start := func(r *pb.StartUpdateRequest) error {
		_, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(r))
		return err
	}
	if err := start(request); err != nil {
		t.Fatal(err)
	}
	saved := c.update()
	if err := start(request); err != nil || saved.ScheduleId == "" || c.update().ScheduleId != saved.ScheduleId {
		t.Fatal("repeat", saved, err)
	}
	c.stop()
	c.startController()
	if got := c.update(); got.State != pb.UpdateState_UPDATE_STATE_SCHEDULED || got.ScheduleId != saved.ScheduleId {
		t.Fatal(got)
	}
	cancel := func(from device, id string) error {
		_, err := from.catalog().CancelUpdate(t.Context(), connect.NewRequest(&pb.CancelUpdateRequest{Change: change(), Stack: "shop", ScheduleId: id}))
		return err
	}
	wantCode(t, "cancel as operator", cancel(c.deviceWith(pb.Role_ROLE_OPERATOR), saved.ScheduleId), connect.CodePermissionDenied)
	if err := cancel(c.admin, saved.ScheduleId); err != nil {
		t.Fatal(err)
	}
	if c.installedImage().Current != registryFixture {
		t.Fatal("changed before the window")
	}
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if err := start(schedule(c.update(), time.Now().Add(3*time.Second))); err != nil {
		t.Fatal(err)
	}
	if err := cancel(c.admin, saved.ScheduleId); err == nil {
		t.Fatal("an old cancellation canceled a new approval")
	}
	if _, err := c.apply(c.admin, manifestOf("shop", "arch", "docker.io/library/web:3")); err != nil {
		t.Fatal(err)
	}
	if u := c.waitForUpdate(pb.UpdateState_UPDATE_STATE_FAILED); !strings.Contains(u.Error, "changed") {
		t.Fatal(u)
	}
	if got := c.installedImage(); got.Current != "docker.io/library/web:3" {
		t.Fatal(got)
	}
}

func TestUpdateWindowExpires(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	if _, err := c.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture})); err != nil {
		t.Fatal(err)
	}
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	now := time.Now()
	if out, err := line.command("app", "update", "shop", "@web", "--at", now.Add(time.Hour).Format(time.RFC3339), "--until", now.Add(2*time.Hour).Format(time.RFC3339), "--yes").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := line.command("app", "cancel", "shop").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	u := schedule(c.update(), time.Now().Add(2*time.Second))
	u.Ends = timestamppb.New(u.Starts.AsTime().Add(time.Second))
	if _, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(u)); err != nil {
		t.Fatal(err)
	}
	c.stop()
	select {
	case <-time.After(time.Until(u.Ends.AsTime()) + 100*time.Millisecond):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	c.startController()
	if got := c.waitForUpdate(pb.UpdateState_UPDATE_STATE_FAILED); !strings.Contains(got.Error, "window closed") || c.installedImage().Current != registryFixture {
		t.Fatal(got)
	}
}

func TestUpdateWindowBackup(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.applyNtfy("")
	r := schedule(c.update(), time.Now().Add(time.Hour))
	r.WithoutBackup = true
	if _, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(r)); err == nil || !strings.Contains(err.Error(), "backup target") {
		t.Fatal(err)
	}
}

func TestUpdateWindowRestart(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	c.applyNtfy("backup: { target: disk }\n")
	c.waitForBackups(1)
	r := schedule(c.update(), time.Now().Add(3*time.Second))
	if _, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(r)); err != nil {
		t.Fatal(err)
	}
	c.stop()
	c.startController()
	c.waitForUpdate(pb.UpdateState_UPDATE_STATE_SUCCEEDED)
	if len(c.state().Backups) < 2 {
		t.Fatal("missing pre-update backup")
	}
}
