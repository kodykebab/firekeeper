package tests

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// linkNode has a short directory, because the path of a socket has a limit of about 100 characters.
func (c *cluster) linkNode(name string) (containers *fake.Containers, directory string, stop func()) {
	c.Helper()
	root, err := os.MkdirTemp("/tmp", "fk")
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { os.RemoveAll(root) })
	directory, containers = filepath.Join(root, "agent"), fake.New()
	c.enroll(name, directory)
	return containers, directory, c.startAgent(directory, containers)
}

// echo answers with its name and the first line of each connection.
func echo(name string) func(net.Conn) {
	return func(connection net.Conn) {
		defer connection.Close()
		line := make([]byte, 5)
		io.ReadFull(connection, line)
		io.WriteString(connection, name+" "+string(line))
	}
}

func (c *cluster) waitForLink(containers *fake.Containers, stack, name string, port uint16, want string) {
	c.Helper()
	c.waitLonger("the link "+name+" of "+stack+" leads to "+want, func() bool {
		connection, err := containers.DialLink(stack, name, port)
		if err != nil {
			return false
		}
		defer connection.Close()
		connection.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(connection, "hello")
		answer, _ := io.ReadAll(connection)
		return string(answer) == want+" hello"
	})
}

func TestLinks(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	arch, archDirectory, stopArch := c.linkNode("arch")
	attic, _, _ := c.linkNode("attic")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	linked := strings.Replace(manifestOf("notes", "arch", "web:1"), "workloads:", "links: { shop-db: { workload: shop/web, port: 5432 } }\nworkloads:", 1)

	plan, err := c.plan(c.admin, linked)
	if err != nil || !plan.GetChangesLinks() || !strings.Contains(strings.Join(plan.GetWarnings(), "\n"), "leads nowhere until the workload shop/web exists") {
		t.Fatalf("%v, %v", plan, err)
	}
	if _, err := c.apply(c.admin, linked); err != nil {
		t.Fatal(err)
	}
	if links := c.stack("notes").GetLinks(); len(links) != 1 || links[0].GetProblem() == "" {
		t.Errorf("a link without a target: %v", links)
	}
	if _, err := c.apply(c.admin, manifestOf("shop", "attic", "db:1")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	shop := c.workload("shop").GetId()
	attic.Serve(shop, echo("attic"))
	c.waitForLink(arch, "notes", "shop-db", 5432, "attic")
	if links := c.stack("notes").GetLinks(); links[0].GetProblem() != "" || links[0].GetWorkload() != "shop/web" {
		t.Errorf("a link with a target: %v", links)
	}
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "notes"}))
	if err != nil || !strings.Contains(exported.Msg.GetManifest(), "workload: shop/web") {
		t.Errorf("the export: %v, %v", exported, err)
	}

	// Nothing but the saved link may use the port, and a link needs a right on its target.
	keeper := c.deviceWith(pb.Role_ROLE_VIEWER)
	_, err = c.apply(keeper, linked)
	wantCode(t, "an apply by a viewer", err, connect.CodePermissionDenied)
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Stack: "notes"}})); err != nil {
		t.Fatal(err)
	}
	own := c.device(key)
	if _, err := c.apply(own, strings.Replace(linked, "web:1", "web:2", 1)); err != nil {
		t.Errorf("the owner of the stack cannot change its image: %v", err)
	}
	_, err = c.apply(own, strings.Replace(linked, "5432", "5433", 1))
	wantCode(t, "another port of a foreign stack", err, connect.CodePermissionDenied)

	// The link works without the controller, also after a restart of the agent.
	c.stop()
	stopArch()
	c.startAgent(archDirectory, arch)
	c.waitForLink(arch, "notes", "shop-db", 5432, "attic")
	c.startController()

	// It follows its target to another node, here the same one.
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	arch.Serve(shop, echo("arch"))
	if _, err := c.admin.stacks().StartMove(t.Context(), connect.NewRequest(&pb.StartMoveRequest{Change: change(), Stack: "shop", Node: "arch", Revision: c.stack("shop").GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitForLink(arch, "notes", "shop-db", 5432, "arch")
	if _, err := c.apply(c.admin, strings.Replace(linked, "5432", "5433", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitForLink(arch, "notes", "shop-db", 5433, "arch")

	if _, err := c.apply(c.admin, strings.Replace(manifestOf("notes", "arch", "web:1"), "web:1", "web:2", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the link is gone", func() bool {
		_, err := arch.DialLink("notes", "shop-db", 5433)
		return err != nil
	})
}
