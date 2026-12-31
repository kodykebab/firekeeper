package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestTopology(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	linked := strings.Replace(manifestOf("notes", "base", "web:1"), "workloads:", "links: { cache: { workload: files/web, port: 5432 } }\nworkloads:", 1)
	for _, text := range []string{manifestOf("files", "spare", "postgres:16"), linked} {
		if _, err := c.apply(c.admin, text); err != nil {
			t.Fatal(err)
		}
	}
	line := c.commandLine(pb.Role_ROLE_VIEWER)
	if output, err := line.command("topology", "--view", "dependencies", "stack/notes").CombinedOutput(); err != nil || !strings.Contains(string(output), "workload/files/web") || strings.Contains(string(output), "stack/files") {
		t.Fatalf("focus: %s %v", output, err)
	}
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER, Stack: "notes"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER}})); err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{"physical", "dependencies", "network", "storage", "health"} {
		req := connect.NewRequest(&pb.ListTopologyRequest{View: view})
		all, err := c.admin.metrics().ListTopology(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if view == "dependencies" && (len(all.Msg.Connections) != 3 || !strings.Contains(all.Msg.String(), "database")) {
			t.Fatal(all.Msg)
		}
		scoped, err := c.device(key).metrics().ListTopology(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(scoped.Msg.Items) != 2 || len(scoped.Msg.Connections) != 1 || strings.Contains(scoped.Msg.String(), "files/") {
			t.Fatal(scoped.Msg)
		}
	}
}
