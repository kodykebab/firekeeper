package tests

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const wiki = `title: Wiki
description: Keeps notes.
homepage: https://example.com
version: VERSION
page: { workload: wiki, port: 80 }
stack:
  volumes: { wiki-data: {} }
  workloads:
    wiki:
      container:
        image: example.com/wiki:VERSION@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
        memory: 64Mi
        env: { KEY: { secret: key } }
        mounts: [{ volume: wiki-data, path: /data }]
      health: { tcp: 80 }
`

func catalogArchive(t *testing.T, definition string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	zipped := gzip.NewWriter(&buffer)
	files := tar.NewWriter(zipped)
	if err := files.WriteHeader(&tar.Header{Name: "apps-main/apps/wiki.yaml", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(definition))}); err != nil {
		t.Fatal(err)
	}
	files.Write([]byte(definition))
	files.Close()
	zipped.Close()
	return buffer.Bytes()
}

func (c *cluster) setCatalog(url string) error {
	_, err := c.admin.catalog().SetCatalog(c.Context(), connect.NewRequest(&pb.SetCatalogRequest{Change: change(), Name: "mine", Url: url}))
	return err
}

func (c *cluster) catalogs() []*pb.Catalog {
	c.Helper()
	response, err := c.admin.catalog().ListCatalogs(c.Context(), connect.NewRequest(&pb.ListCatalogsRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetCatalogs()
}

func TestCommunityCatalog(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	var content atomic.Pointer[[]byte]
	publish := func(definition string) {
		archive := catalogArchive(t, definition)
		content.Store(&archive)
	}
	publish(strings.ReplaceAll(wiki, "VERSION", "1.0.0"))
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/apps.tar.gz":
			writer.Write(*content.Load())
		case "/plain":
			http.Redirect(writer, request, "http://example.com/apps.tar.gz", http.StatusFound)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	c.configuration.CatalogClient = server.Client()
	c.stop()
	c.startController()
	c.addNodeWithVolumes("arch")

	for path, want := range map[string]string{"/missing?token=hidden": "status 404", "/plain": "without https"} {
		if err := c.setCatalog(server.URL + path); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v", path, err)
		}
	}
	wantCode(t, "a catalog without https", c.setCatalog("http://example.com/apps.tar.gz"), connect.CodeInvalidArgument)
	wantCode(t, "a catalog with a password", c.setCatalog("https://me:hidden@example.com/apps.tar.gz"), connect.CodeInvalidArgument)
	if err := c.setCatalog(server.URL + "/apps.tar.gz"); err != nil {
		t.Fatal(err)
	}

	c.stop()
	c.startController()
	if _, err := c.admin.secrets().Set(t.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: "wiki-key", Value: []byte("test-password-1")})); err != nil {
		t.Fatal(err)
	}
	draft := c.installApp(&pb.CatalogServiceDraftRequest{App: "mine/wiki", Node: "arch"})
	if strings.Join(draft.GetExistingSecrets(), " ") != "wiki-key" || len(draft.GetMissingSecrets()) > 0 {
		t.Errorf("the draft is %v", draft)
	}
	if workload := c.workload("wiki"); workload.GetName() != "wiki" {
		t.Errorf("the workload is %v", workload)
	}

	publish(strings.ReplaceAll(wiki, "VERSION", "1.1.0"))
	if err := c.setCatalog(server.URL + "/apps.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if update := c.update(); update.GetApp() != "mine/wiki" || update.GetFrom() != "1.0.0" || update.GetTo() != "1.1.0" {
		t.Errorf("the update is %v", update)
	}
	if err := c.startUpdate(c.admin, true); err != nil {
		t.Errorf("the update does not start: %v", err)
	}

	// A catalog that breaks its rules later replaces nothing.
	publish(strings.ReplaceAll(wiki, "health:", "ssh: { user: me }\n      health:"))
	if err := c.setCatalog(server.URL + "/apps.tar.gz"); err == nil || !strings.Contains(err.Error(), "the app wiki") {
		t.Errorf("an app with an SSH server: %v", err)
	}
	if catalogs := c.catalogs(); len(catalogs) != 1 || catalogs[0].GetApps() != 1 || catalogs[0].GetProblem() != "" {
		t.Errorf("the catalogs are %v", catalogs)
	}

	// The daily download reports the same problem, and later gets the new version.
	c.ageCatalogs()
	c.waitFor("the failed download", func() bool {
		return strings.Contains(c.catalogs()[0].GetProblem(), "the app wiki") && c.catalogs()[0].GetApps() == 1
	})
	publish(strings.ReplaceAll(wiki, "VERSION", "1.2.0"))
	c.ageCatalogs()
	c.waitFor("the good download", func() bool { return c.catalogs()[0].GetProblem() == "" })

	if _, err := c.admin.catalog().RemoveCatalog(t.Context(), connect.NewRequest(&pb.RemoveCatalogRequest{Change: change(), Name: "mine"})); err != nil {
		t.Fatal(err)
	}
	_, err := c.admin.catalog().Draft(t.Context(), connect.NewRequest(&pb.CatalogServiceDraftRequest{App: "mine/wiki", Stack: "second", Node: "arch"}))
	wantCode(t, "an app of a removed catalog", err, connect.CodeInvalidArgument)
	if len(c.catalogs()) > 0 || c.workload("wiki") == nil {
		t.Error("the removal of the catalog changed the app")
	}
}

// TestUpdateAsksForRights lets a new version ask for the local network and a port. The old version runs until the user
// agrees, and it gets back its old access when the new one fails.
func TestUpdateAsksForRights(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	var content atomic.Pointer[[]byte]
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.Write(*content.Load()) }))
	defer server.Close()
	publish := func(version, settings string) {
		c.Helper()
		archive := catalogArchive(t, strings.NewReplacer("VERSION", version, "memory: 64Mi", "memory: 64Mi"+settings, "tcp: 80", "http: { port: 80, path: / }").Replace(wiki))
		content.Store(&archive)
		if err := c.setCatalog(server.URL); err != nil {
			t.Fatal(err)
		}
	}
	c.configuration.CatalogClient = server.Client()
	c.stop()
	c.startController()
	arch := c.addNodeWithVolumes("arch")
	publish("1.0.0", "")
	if draft := c.installApp(&pb.CatalogServiceDraftRequest{App: "mine/wiki", Node: "arch"}); len(draft.GetRights()) > 0 {
		t.Errorf("the first version asks for %q", draft.GetRights())
	}
	id := c.workload("wiki").GetId()
	arch.ServeHTTP(id, 200)
	c.waitForSummary("wiki", pb.Summary_SUMMARY_RUNNING)

	const rights = "\n        lan: true\n        ports: [{ container: 80, host: 8080, bind: lan }]"
	publish("1.1.0", rights)
	newest := func() *pb.AppUpdate {
		response, err := c.admin.catalog().ListUpdates(t.Context(), connect.NewRequest(&pb.ListUpdatesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetUpdates()[len(response.Msg.GetUpdates())-1] // the first one can be the last try
	}
	update := func(agreed []string) error {
		_, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(&pb.StartUpdateRequest{
			Change: change(), Stack: "wiki", App: "mine/wiki", To: newest().GetTo(), WithoutBackup: true, AgreedRights: agreed,
		}))
		return err
	}
	wanted := newest().GetNewRights()
	if len(wanted) != 2 || !strings.Contains(wanted[0], "local network") || !strings.Contains(wanted[1], "8080/tcp") {
		t.Fatalf("the new version asks for %q", wanted)
	}
	wantCode(t, "an update without all rights", update(wanted[:1]), connect.CodeInvalidArgument)
	other := strings.Replace(manifestOf("other", "arch", "example/web:1"), "64Mi", "64Mi, ports: [{ container: 80, host: 8080 }]", 1)
	if _, err := c.apply(c.admin, other); err != nil {
		t.Fatal(err)
	}
	if err := update(wanted); err == nil || !strings.Contains(err.Error(), "both use the host port") {
		t.Errorf("a port that another app uses: %v", err)
	}
	if _, err := c.apply(c.admin, strings.Replace(other, "host: 8080", "host: 8081", 1)); err != nil {
		t.Fatal(err)
	}
	if c.workload("wiki").GetGeneration() != 1 {
		t.Error("a refused update changed the app")
	}

	access := func() string {
		exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "wiki"}))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(strings.Contains(exported.Msg.GetManifest(), "lan: true"), strings.Contains(exported.Msg.GetManifest(), "8080"))
	}
	// One good health check would complete the update before the first crash.
	arch.ServeHTTP(id, 500)
	if err := update(wanted); err != nil {
		t.Fatal(err)
	}
	if got := access(); got != "true true" {
		t.Errorf("the new version has the access %s", got)
	}
	c.waitLonger("the update gives up", func() bool {
		if access() == "true true" {
			arch.Crash(id)
		} else {
			arch.ServeHTTP(id, 200)
		}
		return c.update().GetState() == pb.UpdateState_UPDATE_STATE_FAILED
	})
	if got := access(); got != "false false" {
		t.Errorf("the old version has the access %s", got)
	}

	publish("1.2.0", rights)
	c.waitForSummary("wiki", pb.Summary_SUMMARY_RUNNING)
	if err := update(newest().GetNewRights()); err != nil {
		t.Fatal(err)
	}
	c.waitForUpdate(pb.UpdateState_UPDATE_STATE_SUCCEEDED)
	publish("1.3.0", rights)
	if next := newest(); next.GetTo() != "1.3.0" || len(next.GetNewRights()) > 0 {
		t.Errorf("the version after that asks again: %v", next)
	}
}

// ageCatalogs restarts the controller as if the last download was long ago.
func (c *cluster) ageCatalogs() {
	c.Helper()
	c.stop()
	c.changeDatabase("firekeeper.db", func(database *sql.DB) error {
		_, err := database.Exec("UPDATE catalogs SET tried_at = 1")
		return err
	})
	c.startController()
}
