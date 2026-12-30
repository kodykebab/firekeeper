package tests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func testedRepository(command string) string {
	return strings.Replace(repositoryManifest("main"), "github:", "tests: { image: node:26, run: ["+command+"] }, github:", 1)
}

func (c *cluster) pullTests(id string) []*pb.Deploy {
	c.Helper()
	list, err := c.admin.deploys().List(c.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: id}))
	if err != nil {
		c.Fatal(err)
	}
	return list.Msg.GetPullTests()
}

func TestPullTests(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, testedRepository("npm test")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	before := c.workload("shop")
	id := before.GetId()
	hub.propose(7, "open", "stranger/shop", "b")
	hub.propose(8, "closed", "owner/shop", "c")
	hub.propose(9, "open", "Owner/SHOP", "d")
	c.statusIs(hub, "d", "success Tests passed")
	tests := c.pullTests(id)
	if len(tests) != 1 || tests[0].GetCommit().GetPullRequest() != 9 || tests[0].GetImage() != "" || tests[0].GetCanRollBack() {
		t.Fatalf("tests: %v", tests)
	}
	log, err := c.admin.deployLog(t.Context(), tests[0].GetId())
	if err != nil || !strings.Contains(log, "$ npm test") || strings.Contains(log, "building") {
		t.Fatalf("log: %q, %v", log, err)
	}
	_, err = c.deviceWith(pb.Role_ROLE_VIEWER).deployLog(t.Context(), tests[0].GetId())
	wantCode(t, "a viewer reads a test log", err, connect.CodePermissionDenied)
	hub.set(func() {
		if hub.downloads != 2 {
			t.Errorf("got %d downloads for a branch and one eligible pull request", hub.downloads)
		}
		for _, sent := range hub.statuses {
			if sent.Commit != "a" && (sent.Commit != "d" || sent.Context != "firekeeper/shop/web (tests)" || sent.TargetURL != "") {
				t.Errorf("unexpected status: %+v", sent)
			}
		}
	})
	if after := c.workload("shop"); after.GetImage() != before.GetImage() || after.GetGeneration() != before.GetGeneration() || len(c.history(c.admin, id)) != 1 {
		t.Fatal("a pull request changed the deployment")
	}
	calls := containers.Calls()
	if slices.Contains(calls[slices.Index(calls, "build")+1:], "build") {
		t.Fatalf("extra build: %v", calls)
	}

	// Finish the branch status before the outage or its retry delay also holds back the next pull status.
	c.statusIs(hub, "a", appRuns)
	hub.set(func() { hub.down = true })
	c.waitFor("an unreadable list keeps the last result", func() bool {
		list, err := c.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: id}))
		return err == nil && list.Msg.GetPullRequestsProblem() != "" && len(list.Msg.GetPullTests()) == 1 && list.Msg.GetPullTests()[0].GetId() == tests[0].GetId()
	})
	containers.SetPlan(func(name string) fake.Outcome { return fake.Outcome{Refuse: name == "test"} })
	hub.propose(9, "open", "owner/shop", "e")
	hub.set(func() { hub.down = false })
	c.statusIs(hub, "e", "failure Tests failed")
	failed := c.pullTests(id)[0]
	if failed.GetProblem() == "" || failed.GetId() == tests[0].GetId() {
		t.Fatalf("failed: %v", failed)
	}
	containers.SetPlan(nil)
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	hub.propose(10, "open", "owner/shop", "f")
	c.statusIs(hub, "f", "success Tests passed")
	if tests := c.pullTests(id); len(tests) != 2 || tests[1].GetId() != failed.GetId() {
		t.Fatalf("a restart repeated a failed test: %v", tests)
	}
	if _, err := c.apply(c.admin, testedRepository("npm run check")); err != nil {
		t.Fatal(err)
	}
	c.statusIs(hub, "e", "success Tests passed")
	hub.propose(9, "closed", "owner/shop", "e")
	c.waitFor("the closed pull request to disappear", func() bool { return len(c.pullTests(id)) == 1 })
}

func TestPullTestDatabases(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	c.setSecret("api-key")
	manifest := strings.Replace(testedRepository("npm test"), "run:", "databases: [postgres], run:", 1)
	manifest = strings.Replace(manifest, "container: {", "container: { env: { API_KEY: { secret: api-key } },", 1)
	if _, _, err := c.applyWith(c.admin, manifest, newDatabase("shop", "web", pb.Database_DATABASE_POSTGRES)); err != nil {
		t.Fatal(err)
	}
	workloads := c.stack("shop").GetWorkloads()
	id := workloads[slices.IndexFunc(workloads, func(w *pb.Workload) bool { return w.GetName() == "web" })].GetId()
	c.waitFor("the branch build", func() bool {
		history := c.history(c.admin, id)
		return len(history) > 0 && history[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	branch := containers.TakeTestDatabases()
	hub.propose(12, "open", "owner/shop", "b")
	c.waitFor("the pull request test", func() bool {
		tests := c.pullTests(id)
		return len(tests) == 1 && tests[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	copies := containers.TakeTestDatabases()
	if len(branch) != 1 || len(copies) != 1 {
		t.Fatal("each run needs its own database")
	}
	password := copies[0].Environment["POSTGRES_PASSWORD"]
	log, err := c.admin.deployLog(t.Context(), c.pullTests(id)[0].GetId())
	if err != nil || password == "" || password == branch[0].Environment["POSTGRES_PASSWORD"] || !strings.Contains(log, ":"+password+"@postgres:") || strings.Contains(log, "API_KEY") || strings.Contains(log, "value of api-key") {
		t.Fatal("the pull request did not get only its own database credentials")
	}
}

func TestPullTestYieldsToDeploy(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	if _, err := c.apply(c.admin, testedRepository("npm test")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	id := c.workload("shop").GetId()
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "test" {
			return fake.Outcome{Delay: time.Minute}
		}
		return fake.Outcome{}
	})
	hub.propose(6, "open", "owner/shop", "b")
	c.waitFor("the slow test", func() bool {
		calls := containers.Calls()
		return slices.Contains(calls[slices.Index(calls, "build")+1:], "test")
	})
	containers.SetPlan(nil)
	if _, _, err := c.deploy(t.Context(), c.admin, id, "", "from a directory"); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the interrupted test to finish on its next try", func() bool {
		tests := c.pullTests(id)
		return len(tests) == 1 && tests[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	if len(c.history(c.admin, id)) != 2 {
		t.Fatal("the test entered the deployment history")
	}
}

func TestStopPullTest(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	if err := c.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, testedRepository("npm test")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	id := c.workload("shop").GetId()
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "test" {
			return fake.Outcome{Delay: time.Minute}
		}
		return fake.Outcome{}
	})
	hub.propose(6, "open", "owner/shop", "b")
	c.statusIs(hub, "b", "pending Firekeeper tests this commit")
	stop := connect.NewRequest(&pb.StopDeployRequest{DeployId: c.pullTests(id)[0].GetId()})
	_, err := c.deviceWith(pb.Role_ROLE_VIEWER).deploys().StopDeploy(t.Context(), stop)
	wantCode(t, "a viewer stops a test", err, connect.CodePermissionDenied)
	if _, err := c.admin.deploys().StopDeploy(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	c.statusIs(hub, "b", "error Somebody stopped the tests")
	containers.SetPlan(nil)
	hub.propose(7, "open", "owner/shop", "c")
	c.statusIs(hub, "c", "success Tests passed")
	if tests := c.pullTests(id); len(tests) != 2 || tests[1].GetState() != pb.DeployState_DEPLOY_STATE_STOPPED {
		t.Fatalf("stopped test repeated: %v", tests)
	}
}

func TestPullTestsOutsidePreviewLimit(t *testing.T) {
	c, hub, _ := newGitHub(t)
	c.connectGitHub()
	c.setSecret("db-password")
	c.setSecret("preview-db-password")
	hub.propose(7, "open", "owner/shop", "b")
	hub.propose(8, "open", "owner/shop", "c")
	hub.propose(9, "open", "stranger/shop", "d")
	manifest := strings.Replace(previewedShop, "previews: 2", "previews: 1", 1)
	manifest = strings.Replace(manifest, "github:", "tests: { image: node:26, run: [npm test] }, github:", 1)
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.previewRuns("shop-pr-8", "cccc")
	id := c.stack("shop").GetWorkloads()[2].GetId()
	c.waitFor("only the pull request outside the limit", func() bool {
		tests := c.pullTests(id)
		return len(tests) == 1 && tests[0].GetCommit().GetPullRequest() == 7 && tests[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	hub.propose(10, "open", "owner/shop", "e")
	c.previewRuns("shop-pr-10", "eeee")
	c.previewStops("shop-pr-8")
	hub.propose(8, "open", "owner/shop", "f")
	c.waitFor("a new head outside the limit", func() bool {
		tests := c.pullTests(id)
		return len(tests) == 2 && strings.HasPrefix(tests[0].GetCommit().GetId(), "ffff")
	})
}

// TestHostPullTests runs the proposed source even though its Dockerfile cannot build.
func TestHostPullTests(t *testing.T) {
	socket := runtimeSocket(t)
	t.Parallel()
	c, hub := gitHubCluster(t)
	h := newHostIn(c, socket, "")
	h.connectGitHub()
	hub.push("a", map[string]string{"app/Dockerfile": "FROM " + busybox + "\nCOPY index.html /www/index.html\nCMD " + serveWeb + "\n", "app/index.html": "branch"})
	h.applyWorkloads("", "  web:\n    container: { build: { github: owner/shop, branch: main, directory: app, tests: { image: "+busybox+", run: [\"cat Dockerfile\"] } }, memory: 32Mi, init: true }\n")
	id := h.only().GetId()
	h.waitUntil("the branch to serve its page", time.Now().Add(3*time.Minute), func() bool {
		body, err := h.get(t.Context(), id)
		return err == nil && body == "branch" && h.only().GetStatus().GetRuntimeId() != ""
	})
	before := h.only().GetStatus().GetRuntimeId()
	hub.propose(9, "open", "owner/shop", "b")
	h.waitUntil("the pull request", time.Now().Add(3*time.Minute), func() bool {
		tests := h.pullTests(id)
		return h.only().GetImage() != "" && len(tests) == 1 && tests[0].GetEndedAt() != nil
	})
	h.wantAnswer(id, "branch")
	if after := h.only().GetStatus().GetRuntimeId(); after != before {
		t.Errorf("the test replaced %s with %s", before, after)
	}
	test := h.pullTests(id)[0]
	log, err := h.admin.deployLog(t.Context(), test.GetId())
	if err != nil || !strings.Contains(log, "change b") || test.GetState() != pb.DeployState_DEPLOY_STATE_SUCCEEDED || len(h.history(h.admin, id)) != 1 {
		t.Fatalf("test %v: %v, %q", test, err, log)
	}
}
