package tests

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/client"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func TestReadAPI(t *testing.T) {
	c := newCluster(t)
	c.addNode("first")
	for _, name := range []string{"notes", "photos"} {
		if _, err := c.apply(c.admin, manifestOf(name, "first", "web:1")); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "controller.json")
	saved := remote.Controller{Addresses: c.configuration.Listen, PublicKey: c.controllerKey}
	if err := saved.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Open(dir); err == nil {
		t.Fatal("accepted a missing device key")
	}
	key, err := identity.CreateKey(filepath.Join(dir, "device.key"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	open := func() *client.Client {
		reader, err := client.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reader.Close)
		return reader
	}
	reader := open()
	ctx := t.Context()
	me, err := reader.WhoAmI(ctx)
	if err != nil || me.GetDevice().GetId() != id {
		t.Fatalf("identity: %v", err)
	}
	nodes, err := reader.Nodes(ctx)
	if err != nil || len(nodes.GetNodes()) != 1 {
		t.Fatalf("nodes: %v, %v", nodes, err)
	}
	if _, err := reader.Discover(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	photos := c.workload("photos")
	if _, err := reader.Deployments(ctx, photos.GetId()); err != nil {
		t.Fatal(err)
	}
	identities := c.admin.identities()
	if _, err := identities.Grant(ctx, connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER, Stack: "notes"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := identities.RevokeGrant(ctx, connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER}})); err != nil {
		t.Fatal(err)
	}
	stacks, err := reader.Stacks(ctx)
	if err != nil || len(stacks.GetStacks()) != 1 || stacks.GetStacks()[0].GetName() != "notes" {
		t.Fatalf("scoped stacks: %v, %v", stacks, err)
	}
	nodes, err = reader.Nodes(ctx)
	if err != nil || len(nodes.GetNodes()) != 0 {
		t.Fatalf("scoped nodes: %v, %v", nodes, err)
	}
	for stack, count := range map[string]int{"": 1, "notes": 1, "photos": 0} {
		workloads, err := reader.Workloads(ctx, stack)
		if err != nil || len(workloads.GetWorkloads()) != count {
			t.Fatalf("workloads for %q: %v, %v", stack, workloads, err)
		}
	}
	_, err = reader.Discover(ctx, "first")
	wantCode(t, "discovery with a stack grant", err, connect.CodePermissionDenied)
	_, err = reader.Deployments(ctx, photos.GetId())
	wantCode(t, "hidden workload", err, connect.CodePermissionDenied)
	// A reserved listener accepts TCP but never completes the handshake.
	stalled := remote.Controller{Addresses: []string{c.reserveAddress()}, PublicKey: c.controllerKey}
	if err := stalled.Save(path); err != nil {
		t.Fatal(err)
	}
	slow := open()
	expired, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := slow.WhoAmI(expired); !errors.Is(err, context.DeadlineExceeded) && connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("expired deadline: %v", err)
	}
	saved.PublicKey = newKey(t).Public()
	if err := saved.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := open().WhoAmI(ctx); err == nil {
		t.Fatal("accepted a changed controller key")
	}
	if _, err := identities.Revoke(ctx, connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.WhoAmI(ctx); err == nil {
		t.Fatal("revoked device still has access")
	}
}
