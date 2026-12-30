package tests

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func withChecks(manifest, timeout string) string {
	return strings.Replace(manifest, "github:", "wait_for: {workflows: [ci.yml], statuses: [lint], timeout: "+timeout+"}, github:", 1)
}

// results sets the next answers for a single SHA. Other commits have no results.
func (g *fakeGitHub) results(head, workflow, lint string) {
	sha := strings.Repeat(head, 40)
	g.set(func() {
		g.checks = func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/statuses") {
				if !strings.Contains(r.URL.Path, sha) {
					http.NotFound(w, r)
					return
				}
				statuses := []status{{Context: "firekeeper/shop/web", State: "success"}}
				if lint != "" {
					statuses = append(statuses, status{Context: "lint", State: lint})
				}
				json.NewEncoder(w).Encode(statuses)
				return
			}
			if workflow == "forbidden" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var runs []any
			if r.URL.Query().Get("head_sha") == sha && workflow != "" {
				runs = append(runs, map[string]any{"head_sha": sha, "path": ".github/workflows/ci.yml", "status": workflow, "conclusion": "success", "run_number": 1, "run_attempt": 1})
			}
			json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
		}
	})
}

func (c *cluster) waitsForResult(head, reason string) time.Time {
	c.Helper()
	var commit *pb.Commit
	c.waitFor(head+" waits for "+reason, func() bool {
		commit = c.commit()
		return !commit.GetBuilding() && strings.HasPrefix(commit.GetId(), head) && strings.Contains(commit.GetWaitingFor(), reason) && commit.GetWaitUntil() != nil
	})
	return commit.GetWaitUntil().AsTime()
}

func TestGitHubChecks(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	hub.results("a", "", "")
	if _, err := c.apply(c.admin, withChecks(repositoryManifest("main"), "1h")); err != nil {
		t.Fatal(err)
	}
	deadline := c.waitsForResult("aaaa", "ci.yml (missing)")
	hub.results("a", "forbidden", "")
	c.waitsForResult("aaaa", "read access to Actions")
	hub.set(func() { hub.down = true })
	c.waitsForResult("aaaa", "502")
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	hub.results("a", "completed", "")
	hub.set(func() { hub.down = false })
	if next := c.waitsForResult("aaaa", "lint (missing)"); !next.Equal(deadline) {
		t.Fatalf("deadline moved from %v to %v", deadline, next)
	}
	hub.push("b", map[string]string{"app/Dockerfile": "two"})
	hub.results("a", "completed", "success")
	if next := c.waitsForResult("bbbb", "ci.yml (missing)"); !next.After(deadline) {
		t.Fatal("new commit kept the old deadline")
	}
	hub.results("b", "completed", "failure")
	c.waitsForResult("bbbb", "lint (failure)")
	hub.set(func() {
		if hub.downloads != 0 {
			t.Error("downloaded a commit before it passed")
		}
	})
	hub.results("b", "completed", "success")
	c.commitIs("bbbb", "")
	c.runs(c.workload("shop").GetImage())
	hub.set(func() {
		if hub.downloads != 1 {
			t.Errorf("downloads: %d", hub.downloads)
		}
	})
}

func TestGitHubChecksTimeout(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	hub.results("a", "completed", "success")
	if _, err := c.apply(c.admin, withChecks(repositoryManifest("main"), "2s")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	first := c.workload("shop").GetImage()
	c.runs(first)
	hub.results("b", "in_progress", "success")
	hub.push("b", map[string]string{"app/Dockerfile": "two"})
	c.waitsForResult("bbbb", "in_progress")
	c.commitIs("bbbb", "timed out")
	hub.results("b", "completed", "success")
	time.Sleep(350 * time.Millisecond)
	c.commitIs("bbbb", "timed out")
	c.runs(first)
	hub.results("b", "queued", "success")
	c.buildCommit()
	c.waitsForResult("bbbb", "queued")
	hub.set(func() {
		if hub.downloads != 1 {
			t.Error("timeout or retry bypassed the checks")
		}
	})
	hub.results("b", "completed", "success")
	c.commitIs("bbbb", "")
	if c.workload("shop").GetImage() == first {
		t.Error("retry never deployed the new image")
	}
}

func TestGitHubChecksChangeDuringBuild(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	hub.results("a", "completed", "success")
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "build" {
			hub.results("a", "in_progress", "")
		}
		return fake.Outcome{}
	})
	if _, err := c.apply(c.admin, withChecks(repositoryManifest("main"), "1h")); err != nil {
		t.Fatal(err)
	}
	c.waitsForResult("aaaa", "in_progress")
	c.statusIs(hub, "a", "pending Waiting for GitHub checks")
	for _, text := range hub.sent("a") {
		if strings.HasPrefix(text, "failure ") {
			t.Errorf("reported a failure during a rerun: %s", text)
		}
	}
	if c.workload("shop").GetImage() != "" {
		t.Error("the image changed during a rerun")
	}
	containers.SetPlan(nil)
	hub.results("a", "completed", "success")
	c.commitIs("aaaa", "")
	c.statusIs(hub, "a", appRuns)
}

// Stop after the agent returned the image, while the last GitHub check is in flight.
func TestStopDuringGitHubCheck(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	hub.results("a", "completed", "success")
	checking, resume := make(chan struct{}), make(chan struct{})
	hub.set(func() {
		results := hub.checks
		hub.checks = func(w http.ResponseWriter, r *http.Request) {
			if hub.downloads > 0 {
				hub.checks = results
				close(checking)
				select {
				case <-resume:
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
					t.Error("the stop did not finish")
				}
			}
			results(w, r)
		}
	})
	if _, err := c.apply(c.admin, withChecks(repositoryManifest("main"), "1h")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-checking:
	case <-time.After(20 * time.Second):
		t.Fatal("no final check")
	}
	id := c.workload("shop").GetId()
	running := c.history(c.admin, id)[0]
	if _, err := c.admin.deploys().StopDeploy(t.Context(), connect.NewRequest(&pb.StopDeployRequest{DeployId: running.GetId()})); err != nil {
		t.Fatal(err)
	}
	if saved := c.commit(); !strings.Contains(saved.GetProblem(), "stopped this build") {
		t.Fatalf("stop not saved before reply: %v", saved)
	}
	close(resume)
	c.commitIs("aaaa", "stopped this build")
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.commitIs("aaaa", "stopped this build")
	if c.workload("shop").GetImage() != "" || c.history(c.admin, id)[0].GetState() != pb.DeployState_DEPLOY_STATE_STOPPED {
		t.Fatalf("the stop was ignored: %v", c.history(c.admin, id))
	}
}

func TestGitHubChecksAndPullTests(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	hub.results("a", "queued", "")
	hub.propose(8, "open", "owner/shop", "b")
	if _, err := c.apply(c.admin, withChecks(testedRepository("npm test"), "1h")); err != nil {
		t.Fatal(err)
	}
	c.waitsForResult("aaaa", "queued")
	id := c.workload("shop").GetId()
	c.waitFor("pull tests while the branch waits", func() bool {
		tests := c.pullTests(id)
		return len(tests) == 1 && tests[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	before := c.pullTests(id)[0].GetId()
	if _, err := c.apply(c.admin, withChecks(testedRepository("npm test"), "2h")); err != nil {
		t.Fatal(err)
	}
	hub.results("a", "completed", "success")
	c.commitIs("aaaa", "")
	if tests := c.pullTests(id); len(tests) != 1 || tests[0].GetId() != before {
		t.Error("changing the deploy timeout repeated pull tests")
	}
}

func TestGitHubChecksPreview(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	c.setSecret("db-password")
	c.setSecret("preview-db-password")
	hub.propose(12, "open", "owner/shop", "c")
	hub.results("a", "completed", "success")
	if _, err := c.apply(c.admin, withChecks(previewedShop, "1h")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("preview", func() bool { return c.previews()["shop-pr-12"] != nil })
	id := c.stack("shop-pr-12").GetWorkloads()[1].GetId()
	c.waitFor("the preview waits for its own checks", func() bool {
		list, err := c.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: id}))
		return err == nil && strings.Contains(list.Msg.GetCommit().GetWaitingFor(), "ci.yml (missing)")
	})
	hub.results("c", "completed", "success")
	c.previewRuns("shop-pr-12", "cccc")
}

func TestHostGitHubChecks(t *testing.T) {
	socket := runtimeSocket(t)
	t.Parallel()
	c, hub := gitHubCluster(t)
	h := newHostIn(c, socket, "")
	h.connectGitHub()
	push := func(head, page string) {
		hub.push(head, map[string]string{"app/Dockerfile": "FROM " + busybox + "\nCOPY index.html /www/index.html\nCMD " + serveWeb + "\n", "app/index.html": page})
	}
	push("a", "old")
	hub.results("a", "completed", "success")
	h.applyWorkloads("", withChecks("  web:\n    container: { build: { github: owner/shop, branch: main, directory: app }, memory: 32Mi, init: true }\n", "10m"))
	id := h.only().GetId()
	serves := func(page string) {
		h.waitUntil("the app serves "+page, time.Now().Add(3*time.Minute), func() bool {
			body, err := h.get(t.Context(), id)
			return err == nil && body == page
		})
	}
	serves("old")
	before := h.only().GetStatus().GetRuntimeId()
	hub.results("b", "completed", "pending")
	push("b", "new")
	h.waitFor("pending status on the new commit", func() bool {
		list, err := h.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: id}))
		return err == nil && strings.Contains(list.Msg.GetCommit().GetWaitingFor(), "lint (pending)")
	})
	h.wantAnswer(id, "old")
	if h.only().GetStatus().GetRuntimeId() != before || len(h.history(h.admin, id)) != 1 {
		t.Fatal("waiting changed the running version or started a build")
	}
	hub.results("b", "completed", "success")
	serves("new")
}
