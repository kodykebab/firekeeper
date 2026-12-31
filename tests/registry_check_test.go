package tests

import (
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const registryFixture = "docker.io/library/web:1.8.0-alpine"

func imageCluster(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t)
	c.stop()
	c.configuration.CatalogClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		text := ""
		switch r.URL.Path {
		case "/token":
			text = `{"token":"temporary"}`
		case "/v2/library/web/tags/list":
			text = `{"tags":["2.1.0","1.10.0-alpine","1.20.0-beta","2.0.0-alpine","1.9.0-alpine"]}`
		case "/v2/library/web/manifests/2.0.0-alpine":
			text = `{"manifests":[{"platform":{"os":"windows","architecture":"amd64"}}]}`
		case "/v2/library/web/manifests/1.10.0-alpine":
			text = fmt.Sprintf(`{"manifests":[{"platform":{"os":"linux","architecture":"%s"},"digest":"sha256:%s"}]}`, runtime.GOARCH, strings.Repeat("a", 64))
		default:
			return nil, fmt.Errorf("unexpected path")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(text))}, nil
	})}
	c.startController()
	c.addNodeWithVolumes("arch")
	if _, err := c.apply(c.admin, manifestOf("shop", "arch", registryFixture)); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	return c
}

func (c *cluster) installedImage() *pb.RegistryImage {
	c.Helper()
	response, err := c.admin.catalog().ListUpdates(c.Context(), connect.NewRequest(&pb.ListUpdatesRequest{}))
	if err != nil || len(response.Msg.Images) != 1 {
		c.Fatalf("images: %v %v", response, err)
	}
	return response.Msg.Images[0]
}

func TestRegistryCheck(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	request := connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture})
	_, err := c.deviceWith(pb.Role_ROLE_OPERATOR).catalog().CheckImage(t.Context(), request)
	wantCode(t, "check without approval", err, connect.CodePermissionDenied)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	out, err := line.command("app", "check", "shop").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "1.10.0-alpine@sha256:") {
		t.Fatalf("check: %s %v", out, err)
	}
	c.stop()
	c.startController()
	saved := c.installedImage()
	if saved.Major || saved.Problem != "" || saved.CheckedAt == nil || !strings.Contains(saved.Candidate, "1.10.0-alpine@sha256:") || saved.Current != registryFixture {
		t.Fatal(saved)
	}
	if _, err := c.apply(c.admin, manifestOf("shop", "arch", "web:2")); err != nil {
		t.Fatal(err)
	}
	if got := c.installedImage(); got.CheckedAt != nil || got.Candidate != "" {
		t.Fatal(got)
	}
	if _, err := c.admin.catalog().CheckImage(t.Context(), request); err == nil {
		t.Fatal("stale image accepted")
	}
}

func TestRegistryApproval(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	checked, err := c.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture}))
	if err != nil {
		t.Fatal(err)
	}
	offer := c.update()
	if offer.App != "@web" || !offer.Stateless || offer.Images["web"] != checked.Msg.Image.Candidate {
		t.Fatal(offer)
	}
	start := func(revision uint64, image string) error {
		_, err := c.admin.catalog().StartUpdate(t.Context(), connect.NewRequest(&pb.StartUpdateRequest{Change: change(), Stack: "shop", App: offer.App, To: offer.To, Revision: revision, Images: map[string]string{"web": image}}))
		return err
	}
	if err := start(offer.Revision, registryFixture); err == nil {
		t.Fatal("accepted another digest")
	}
	if err := start(offer.Revision+1, offer.Images["web"]); err == nil {
		t.Fatal("accepted another revision")
	}
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	if out, err := line.command("app", "update", "shop", "@web", "--yes").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := c.installedImage(); got.Current != offer.Images["web"] || got.Candidate != "" {
		t.Fatal(got)
	}
	c.stop()
	c.startController()
	c.waitForUpdate(pb.UpdateState_UPDATE_STATE_SUCCEEDED)
}

func TestBatchUpdates(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	if _, err := c.apply(c.admin, manifestOf("more", "arch", registryFixture)); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("more", pb.Summary_SUMMARY_RUNNING)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	for _, stack := range []string{"shop", "more"} {
		if out, err := line.command("app", "check", stack).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if _, err := line.command("app", "batch", "shop/@web", "shop/@web", "--yes").CombinedOutput(); err == nil {
		t.Fatal("duplicate accepted")
	}
	if out, err := line.command("app", "batch", "shop/@web", "more/@web", "--yes").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, stack := range []string{"shop", "more"} {
		if !strings.Contains(c.workload(stack).GetImage(), "1.10.0-alpine@sha256:") {
			t.Fatal(c.workload(stack).GetImage())
		}
	}
}

func TestRegistryChangeDuringCheck(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.stop()
	var first atomic.Bool
	sent := make(chan struct{})
	changed := make(chan struct{})
	c.configuration.CatalogClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if first.CompareAndSwap(false, true) {
			close(sent)
			select {
			case <-changed:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
	})}
	c.startController()
	c.addNodeWithVolumes("arch")
	if _, err := c.apply(c.admin, manifestOf("shop", "arch", registryFixture)); err != nil {
		t.Fatal(err)
	}
	response := make(chan error, 1)
	go func() {
		_, err := c.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture}))
		response <- err
	}()
	select {
	case <-sent:
	case err := <-response:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		t.Fatal("no registry request")
	}
	_, err := c.apply(c.admin, manifestOf("shop", "arch", "web:2"))
	close(changed)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-response; err == nil {
		t.Fatal("saved a result for the old image")
	}
	if got := c.installedImage(); got.CheckedAt != nil {
		t.Fatal(got)
	}
}
