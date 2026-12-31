package tests

import (
	"crypto/rand"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (d device) catalog() pbconnect.CatalogServiceClient {
	return pbconnect.NewCatalogServiceClient(d.http, remote.URL)
}

// installApp does what fk and the web UI do.
func (c *cluster) installApp(request *pb.CatalogServiceDraftRequest) *pb.CatalogServiceDraftResponse {
	c.Helper()
	draft, err := c.admin.catalog().Draft(c.Context(), connect.NewRequest(request))
	if err != nil {
		c.Fatal(err)
	}
	for _, name := range draft.Msg.GetMissingSecrets() {
		if _, err := c.admin.secrets().Set(c.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: name, Value: []byte(rand.Text())})); err != nil {
			c.Fatal(err)
		}
	}
	if _, err := c.apply(c.admin, draft.Msg.GetManifest()); err != nil {
		c.Fatal(err)
	}
	return draft.Msg
}

func (c *cluster) addNodeWithVolumes(name string) *fake.Containers {
	c.Helper()
	root := c.TempDir()
	containers, _ := c.addNode(name, func(options *agent.Options) {
		options.VolumeDirectory = root
		options.Filesystem = func(string) (string, error) { return testFilesystem, nil }
	})
	c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	return containers
}

// TestCatalogInstall installs a new app and adds a database to an existing stack.
func TestCatalogBrowse(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	line := c.commandLine(pb.Role_ROLE_VIEWER)
	run := func(args ...string) string {
		t.Helper()
		out, err := line.command(append([]string{"app"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	list := run("list", "--category", "media", "--max-memory-mib", "512", "--search", "music")
	if !strings.Contains(list, "navidrome") || strings.Contains(list, "jellyfin") {
		t.Fatal(list)
	}
	info := run("show", "navidrome")
	for _, item := range []string{"arm64", "navidrome-music", "@sha256:", "jellyfin"} {
		if !strings.Contains(info, item) {
			t.Fatal(info)
		}
	}
}

func TestCatalogInstall(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNodeWithVolumes("arch")
	list, err := c.deviceWith(pb.Role_ROLE_VIEWER).catalog().List(t.Context(), connect.NewRequest(&pb.CatalogServiceListRequest{}))
	if err != nil || len(list.Msg.GetApps()) < 40 {
		t.Fatalf("the catalog has %d apps: %v", len(list.Msg.GetApps()), err)
	}
	_, err = c.deviceWith(pb.Role_ROLE_OPERATOR).catalog().Draft(t.Context(), connect.NewRequest(&pb.CatalogServiceDraftRequest{App: "memos", Node: "arch"}))
	wantCode(t, "an installation by an operator", err, connect.CodePermissionDenied)
	open, err := c.admin.catalog().Draft(t.Context(), connect.NewRequest(&pb.CatalogServiceDraftRequest{App: "memos"}))
	if err != nil || strings.Contains(open.Msg.GetManifest(), "node:") {
		t.Fatalf("a new stack without a node: %v, %v", open, err)
	}
	if plan, err := c.plan(c.admin, open.Msg.GetManifest()); err != nil || plan.GetNode() != "arch" {
		t.Errorf("the plan of this stack: %v, %v", plan, err)
	}

	if _, err := c.apply(c.admin, manifestOf("shop", "arch", "example/web:1")); err != nil {
		t.Fatal(err)
	}
	draft := c.installApp(&pb.CatalogServiceDraftRequest{App: "postgres", Stack: "shop"})
	if strings.Join(draft.GetMissingSecrets(), " ") != "shop-postgres-password" {
		t.Errorf("the new secrets are %v", draft.GetMissingSecrets())
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	stack := c.stack("shop")
	if len(stack.GetWorkloads()) != 2 || !strings.HasSuffix(stack.GetVolumes()[0].GetDirectory(), "/shop/postgres-data") {
		t.Errorf("the stack is %v", stack)
	}
	_, err = c.admin.catalog().Draft(t.Context(), connect.NewRequest(&pb.CatalogServiceDraftRequest{App: "postgres", Stack: "shop"}))
	wantCode(t, "a second database with the same name", err, connect.CodeInvalidArgument)
	again, err := c.admin.catalog().Draft(t.Context(), connect.NewRequest(&pb.CatalogServiceDraftRequest{App: "postgres", Stack: "other", Node: "arch"}))
	if err != nil || strings.Contains(again.Msg.GetManifest(), "backup") || !strings.Contains(again.Msg.GetManifest(), "other-postgres-password") {
		t.Errorf("a database without backups: %v, %v", again, err)
	}
}
