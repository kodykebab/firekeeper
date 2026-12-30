package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func testedManifest(run string) string {
	return strings.Replace(appManifest("arch"), "build: {}", "build: { tests: { image: node:26, run: ["+run+"], env: { CI: true } } }", 1)
}

func TestBuildTests(t *testing.T) {
	c, id, containers, _ := newApp(t)
	first, _, err := c.deploy(t.Context(), c.admin, id, "", "source |one")
	if err != nil {
		t.Fatal(err)
	}
	c.runs(first.GetImage())
	container := c.workload("shop").GetStatus().GetRuntimeId()
	if _, err := c.apply(c.admin, testedManifest("npm ci, npm test")); err != nil {
		t.Fatal(err)
	}
	c.runs(first.GetImage())
	if now := c.workload("shop").GetStatus().GetRuntimeId(); container == "" || now != container {
		t.Errorf("new tests replaced the container %s by %s", container, now)
	}

	// Both steps get the whole source.
	second, log, err := c.deploy(t.Context(), c.admin, id, "", "source |two")
	if err != nil {
		t.Fatal(err)
	}
	tested, built := strings.Index(log, "testing 11 bytes in docker.io/library/node:26 with map[CI:true] and 4096 MiB\n$ npm ci\n$ npm test\n"), strings.Index(log, "building Dockerfile")
	if tested < 0 || built < tested {
		t.Errorf("the log is %q", log)
	}
	c.runs(second.GetImage())

	if _, err := c.apply(c.admin, testedManifest(`"false", never`)); err != nil {
		t.Fatal(err)
	}
	_, log, err = c.deploy(t.Context(), c.admin, id, "", "source |three")
	wantCode(t, "a failed test", err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), `the test "false" failed with exit code 1`) || strings.Contains(log, "never") || strings.Contains(log, "building") {
		t.Errorf("a failed test: %v, %q", err, log)
	}
	c.runs(second.GetImage())
	if newest := c.history(c.admin, id)[0]; newest.GetState() != pb.DeployState_DEPLOY_STATE_FAILED || !strings.Contains(newest.GetProblem(), "the test") {
		t.Errorf("the failed deploy is %v", newest)
	}

	// Another person can stop tests that run.
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "test" {
			return fake.Outcome{Delay: time.Minute}
		}
		return fake.Outcome{}
	})
	ended := make(chan error, 1)
	go func() {
		_, _, err := c.deploy(t.Context(), c.admin, id, "", "slow")
		ended <- err
	}()
	c.waitFor("tests that run", func() bool { return c.history(c.admin, id)[0].GetState() == pb.DeployState_DEPLOY_STATE_RUNNING })
	if _, err := c.admin.deploys().StopDeploy(t.Context(), connect.NewRequest(&pb.StopDeployRequest{DeployId: c.history(c.admin, id)[0].GetId()})); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		wantCode(t, "stopped tests", err, connect.CodeAborted)
	case <-time.After(10 * time.Second):
		t.Fatal("the tests do not stop")
	}
	containers.SetPlan(nil)
	if _, err := c.apply(c.admin, testedManifest("npm test")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the end of the stopped tests on the node", func() bool {
		_, _, err := c.deploy(t.Context(), c.admin, id, "", "good")
		return err == nil
	})
	if violations := containers.Violations(); len(violations) > 0 {
		t.Errorf("broken rules: %q", violations)
	}
}

// TestCommitTests does not try a commit again whose tests fail, until the tests or the commit change.
func TestCommitTests(t *testing.T) {
	c, hub, _ := newGitHub(t)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	withTests := func(command string) string {
		return strings.Replace(repositoryManifest("main"), "github:", "tests: { image: node:26, run: ["+command+"] }, github:", 1)
	}
	if _, err := c.apply(c.admin, withTests(`"false"`)); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", `the test "false" failed`)
	var downloads int
	hub.set(func() { downloads = hub.downloads })
	time.Sleep(500 * time.Millisecond)
	hub.set(func() {
		if hub.downloads != downloads {
			t.Error("the commit was tested again")
		}
	})
	if c.commit().GetRetryAt() != nil {
		t.Errorf("the next try is at %v", c.commit().GetRetryAt().AsTime())
	}
	if _, err := c.apply(c.admin, withTests("npm test")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	c.runs(c.workload("shop").GetImage())
}
