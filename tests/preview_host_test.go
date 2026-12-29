package tests

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostPreview deletes files that belong to the user of a container, which the agent itself cannot do on rootless Podman.
func TestHostPreview(t *testing.T) {
	socket := runtimeSocket(t)
	t.Parallel()
	hub := &fakeGitHub{files: map[string]map[string]string{}}
	private := map[string]string{"app/Dockerfile": "FROM " + busybox + "\nCMD mkdir -p /data/private && echo x > /data/private/note && chown -R 1234:1234 /data && chmod 700 /data /data/private && exec sleep 600\n"}
	hub.push("a", map[string]string{"app/Dockerfile": "FROM " + busybox + "\nCMD touch /data/note && exec sleep 600\n"})
	server := httptest.NewServer(hub)
	defer server.Close()
	c := newCluster(t)
	c.stop()
	c.configuration.GitHub = controller.GitHubAPI{URL: server.URL, Interval: time.Second}
	c.startController()
	h := newHostIn(c, socket, "")
	if _, err := h.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	hub.propose(3, "open", "owner/shop", "b")
	hub.set(func() { hub.files[strings.Repeat("b", 40)] = private })
	if _, err := h.apply(h.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: shop\nnode: arch\npreviews: 1\nvolumes: { data: {} }\nworkloads:\n  web:\n    container:\n"+
		"      build: { github: owner/shop, branch: main, directory: app }\n      memory: 64Mi\n      init: true\n      mounts: [{ volume: data, path: /data }]\n"); err != nil {
		t.Fatal(err)
	}
	for _, stack := range []string{"shop", "shop-pr-3"} {
		h.waitUntil(stack+" runs", time.Now().Add(2*time.Minute), func() bool {
			response, err := h.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
			return err == nil && len(response.Msg.GetStack().GetWorkloads()) == 1 && response.Msg.GetStack().GetWorkloads()[0].GetSummary() == pb.Summary_SUMMARY_RUNNING
		})
	}
	real, copied := h.onlyVolume("shop"), h.onlyVolume("shop-pr-3")
	h.waitFor("the files of both apps", func() bool {
		_, err := os.Stat(filepath.Join(real, "note"))
		information, copiedErr := os.Stat(copied)
		return err == nil && copiedErr == nil && information.Mode().Perm() == 0o700
	})
	hub.propose(3, "closed", "owner/shop", "b")
	h.waitUntil("the volume of the preview is gone", time.Now().Add(time.Minute), func() bool {
		_, err := os.Stat(filepath.Dir(copied))
		return os.IsNotExist(err)
	})
	if _, err := os.Stat(filepath.Join(real, "note")); err != nil {
		t.Error(err)
	}
}
