package tests

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (c *cluster) setCommitStatuses(enabled bool) error {
	_, err := c.admin.gitHub().SetCommitStatuses(c.Context(), connect.NewRequest(&pb.SetCommitStatusesRequest{Enabled: enabled}))
	return err
}

func (c *cluster) connectGitHub() {
	c.Helper()
	if _, err := c.admin.gitHub().Connect(c.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		c.Fatal(err)
	}
}

// sent returns the statuses of a commit in the form "state description".
func (g *fakeGitHub) sent(commit string) (texts []string) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	for _, one := range g.statuses {
		if one.Commit == commit {
			texts = append(texts, one.State+" "+one.Description)
		}
	}
	return texts
}

func (c *cluster) statusIs(hub *fakeGitHub, commit, want string) {
	c.Helper()
	c.waitFor("the status "+want+" of "+commit, func() bool {
		texts := hub.sent(commit)
		return len(texts) > 0 && texts[len(texts)-1] == want
	})
}

const (
	appStarts   = "pending The new version starts"
	appRuns     = "success The new version runs"
	appReplaced = "error Another version took its place"
)

func TestCommitStatuses(t *testing.T) {
	c, hub, containers := newGitHub(t)
	wantCode(t, "statuses without a token", c.setCommitStatuses(true), connect.CodeInvalidArgument)
	c.connectGitHub()
	manifest := repositoryManifest("main") + "    health: { tcp: 8080, interval: 1s, failures: 1 }\n"
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	time.Sleep(300 * time.Millisecond)
	if texts := hub.sent("a"); len(texts) != 0 {
		t.Fatalf("GitHub got %v before anybody asked for it", texts)
	}
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	// The image exists, but the app does not answer yet.
	c.statusIs(hub, "a", appStarts)
	hub.push("b", map[string]string{"app/Dockerfile": "two"})
	c.statusIs(hub, "a", appReplaced)
	c.statusIs(hub, "b", appStarts)
	// Restart while GitHub is acknowledging the success.
	accepted := make(chan struct{})
	hub.set(func() {
		hub.onStatus = func(one status) {
			if one.State == "success" {
				hub.onStatus = nil
				close(accepted)
				time.Sleep(300 * time.Millisecond)
			}
		}
	})
	id := c.workload("shop").GetId()
	containers.Serve(id, func(connection net.Conn) { connection.Close() })
	select {
	case <-accepted:
	case <-time.After(20 * time.Second):
		t.Fatal("missing success")
	}

	// Neither a restart nor a later failure of the app says something new about the commit.
	c.stop()
	before := hub.sent("b")
	if len(before) == 0 || before[len(before)-1] != appRuns {
		t.Fatalf("before restart: %v", before)
	}
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	containers.Serve(id, nil)
	c.waitForSummary("shop", pb.Summary_SUMMARY_UNHEALTHY)
	time.Sleep(300 * time.Millisecond)
	if texts := hub.sent("b"); !slices.Equal(texts, before) {
		t.Errorf("GitHub got %v", texts)
	}
	containers.Serve(id, func(connection net.Conn) { connection.Close() })

	hub.push("c", map[string]string{"other": "x"})
	c.statusIs(hub, "c", "failure The build failed")

	// A missing permission is a problem to read, and a new token repeats the call.
	hub.set(func() { hub.readOnly = true })
	hub.push("d", map[string]string{"app/Dockerfile": "four"})
	c.waitFor("the problem", func() bool {
		response, err := c.admin.gitHub().Get(t.Context(), connect.NewRequest(&pb.GitHubServiceGetRequest{}))
		return err == nil && len(response.Msg.GetStatusProblems()) == 1 && strings.Contains(response.Msg.GetStatusProblems()[0], "needs the permission Commit statuses")
	})
	c.commitIs("dddd", "")
	hub.set(func() { hub.readOnly = false })
	if err := c.setCommitStatuses(false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if texts := hub.sent("d"); len(texts) != 0 {
		t.Errorf("GitHub got %v although the statuses are off", texts)
	}
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	c.statusIs(hub, "d", appRuns)

	hub.set(func() {
		for _, one := range hub.statuses {
			if one.Context != "firekeeper/shop/web" || one.TargetURL != "" {
				t.Errorf("an app without an address has the status %+v", one)
			}
		}
	})
}

func TestCommitStatusOfAPreview(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.addNode("edge", runsRouter(c.reserveAddress()))
	c.waitForNode("edge", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.connectGitHub()
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	last := func(commit string) (found status) {
		c.waitFor("the good status of "+commit, func() bool {
			hub.mutex.Lock()
			defer hub.mutex.Unlock()
			index := slices.IndexFunc(hub.statuses, func(one status) bool { return one.Commit == commit && one.State == "success" })
			if index >= 0 {
				found = hub.statuses[index]
			}
			return index >= 0
		})
		return found
	}
	hub.propose(12, "open", "owner/shop", "c")
	manifest := strings.Replace(repositoryManifest("main"), "workloads:", "previews: 1\nworkloads:", 1) + "    route: { host: shop.local, port: 8080 }\n"
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	if one := last("a"); one.Context != "firekeeper/shop/web" || !strings.HasPrefix(one.TargetURL, "http://shop.local") {
		t.Errorf("the status of the app is %+v", one)
	}
	if one := last("c"); one.Context != "firekeeper/shop/web (preview)" || !strings.HasPrefix(one.TargetURL, "http://pr-12-shop.local") {
		t.Errorf("the status of the preview is %+v", one)
	}
	// Everybody can read a public repository, so it gets no name of the local network.
	hub.set(func() { hub.isPublic = true })
	hub.propose(12, "open", "owner/shop", "d")
	if one := last("d"); one.TargetURL != "" {
		t.Errorf("a public repository got the address %s", one.TargetURL)
	}
}
