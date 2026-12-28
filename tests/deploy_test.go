package tests

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (d device) deploys() pbconnect.DeployServiceClient {
	return pbconnect.NewDeployServiceClient(d.http, remote.URL)
}

// deploy sends the source as `fk deploy` does. The fake runtime makes the image from it.
func (c *cluster) deploy(ctx context.Context, from device, workloadID, node, source string) (*pb.DeployResult, string, error) {
	stream := from.deploys().Deploy(ctx)
	defer stream.CloseResponse()
	stream.Send(&pb.DeployRequest{Start: &pb.DeployStart{Change: change(), WorkloadId: workloadID, BuildNode: node}})
	first, err := stream.Receive()
	if err != nil {
		return nil, "", err
	}
	if first.GetAccepted().GetDockerfile() != "Dockerfile" {
		c.Errorf("the first reply is %v", first)
	}
	for part := range strings.SplitSeq(source, "|") {
		stream.Send(&pb.DeployRequest{Archive: []byte(part)})
	}
	stream.CloseRequest()
	var log strings.Builder
	for {
		response, err := stream.Receive()
		if err != nil {
			return nil, log.String(), err
		}
		if response.GetResult() != nil {
			return response.GetResult(), log.String(), nil
		}
		log.Write(response.GetLog())
	}
}

func appManifest(node string) string {
	return "apiVersion: firekeeper/v1\nkind: Stack\nname: shop\nnode: " + node +
		"\nworkloads:\n  web:\n    container: { build: {}, memory: 64Mi }\n"
}

func keepsImages(directory string) func(*agent.Options) {
	return func(options *agent.Options) { options.ImageDirectory = directory }
}

// newApp starts a cluster with a stack that nobody deployed yet.
func newApp(t *testing.T) (c *cluster, id string, containers *fake.Containers, stopAgent func()) {
	c = newCluster(t)
	containers, stopAgent = c.addNode("arch", keepsImages(t.TempDir()))
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, appManifest("arch")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_BLOCKED)
	if reason := c.workload("shop").GetStatus().GetReason(); reason != "NOT_DEPLOYED" {
		t.Errorf("the reason is %s", reason)
	}
	return c, c.lastID, containers, stopAgent
}

func (c *cluster) runs(image string) {
	c.Helper()
	c.waitFor("the workload runs "+image, func() bool {
		workload := c.workload("shop")
		return workload.GetSummary() == pb.Summary_SUMMARY_RUNNING && workload.GetImage() == image && workload.GetStatus().GetConverged()
	})
}

func TestDeploy(t *testing.T) {
	c, id, containers, _ := newApp(t)
	first, log, err := c.deploy(t.Context(), c.admin, id, "", "source |one")
	if err != nil || len(first.GetJobIds()) != 1 || !strings.Contains(log, "building Dockerfile") {
		t.Fatalf("%v, %q, %v", first, log, err)
	}
	c.runs(first.GetImage())
	if again, _, err := c.deploy(t.Context(), c.admin, id, "arch", "source |one"); err != nil || len(again.GetJobIds()) != 0 || again.GetImage() != first.GetImage() {
		t.Errorf("the same source: %v, %v", again, err)
	}
	second, _, err := c.deploy(t.Context(), c.admin, id, "", "source |two")
	if err != nil || second.GetImage() == first.GetImage() {
		t.Fatalf("%v, %v", second, err)
	}
	c.runs(second.GetImage())

	// An apply keeps the image, also when it changes something else.
	if _, err := c.apply(c.admin, strings.Replace(appManifest("arch"), "64Mi", "65Mi", 1)); err != nil {
		t.Fatal(err)
	}
	c.runs(second.GetImage())

	workload := c.workload("shop")
	target := &pb.Target{WorkloadId: id, ExpectedGeneration: workload.GetGeneration()}
	back, err := c.admin.deploys().Rollback(t.Context(), connect.NewRequest(&pb.RollbackRequest{Change: change(), Target: target}))
	if err != nil || back.Msg.GetImage() != first.GetImage() {
		t.Fatalf("%v, %v", back, err)
	}
	c.runs(first.GetImage())
	list, err := c.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if deploys := list.Msg.GetDeploys(); len(deploys) != 2 || deploys[0].GetCurrent() || !deploys[1].GetCurrent() || deploys[1].GetActor() != "mac" {
		t.Errorf("deploys %v", deploys)
	}
	target.ExpectedGeneration = c.workload("shop").GetGeneration()
	_, err = c.admin.deploys().Rollback(t.Context(), connect.NewRequest(&pb.RollbackRequest{Change: change(), Target: target}))
	wantCode(t, "no earlier image", err, connect.CodeInvalidArgument)
	if violations := containers.Violations(); len(violations) > 0 {
		t.Errorf("broken rules: %q", violations)
	}
}

func TestDeployRefusals(t *testing.T) {
	c, id, _, stopAgent := newApp(t)
	_, _, err := c.deploy(t.Context(), c.deviceWith(pb.Role_ROLE_OPERATOR), id, "", "source")
	wantCode(t, "an operator", err, connect.CodePermissionDenied)
	_, _, err = c.deploy(t.Context(), c.admin, id, "", "broken")
	wantCode(t, "a build that fails", err, connect.CodeFailedPrecondition)
	_, _, err = c.deploy(t.Context(), c.admin, id, "other", "source")
	wantCode(t, "an unknown node", err, connect.CodeInvalidArgument)
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")); err != nil {
		t.Fatal(err)
	}
	notes := c.workload("notes").GetId()
	_, _, err = c.deploy(t.Context(), c.admin, notes, "", "source")
	wantCode(t, "a workload without build", err, connect.CodeInvalidArgument)
	// The web UI asks for the deploys of every workload.
	list, err := c.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: notes}))
	if err != nil || len(list.Msg.GetDeploys()) != 0 {
		t.Errorf("a workload without build has the deploys %v, %v", list, err)
	}
	stopAgent()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_STALE)
	_, _, err = c.deploy(t.Context(), c.admin, id, "", "source")
	wantCode(t, "no build node", err, connect.CodeInvalidArgument)
	if generation := c.workload("shop").GetGeneration(); generation != 1 {
		t.Errorf("a refused deploy made generation %d", generation)
	}
}

// TestDeployInterrupted covers acceptance test B05 during the build.
func TestDeployInterrupted(t *testing.T) {
	for _, victim := range []string{"caller", "controller", "agent"} {
		t.Run(victim, func(t *testing.T) {
			t.Parallel()
			c, id, containers, stopAgent := newApp(t)
			good, _, err := c.deploy(t.Context(), c.admin, id, "", "good")
			if err != nil {
				t.Fatal(err)
			}
			c.runs(good.GetImage())
			before := c.workload("shop").GetGeneration()

			building := make(chan struct{})
			containers.SetHook("before", func(name string) {
				if name == "build" {
					close(building)
				}
			})
			containers.SetPlan(func(name string) fake.Outcome {
				if name == "build" {
					return fake.Outcome{Delay: 2 * time.Second}
				}
				return fake.Outcome{}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failed := make(chan error, 1)
			go func() {
				_, _, err := c.deploy(ctx, c.admin, id, "", "next")
				failed <- err
			}()
			<-building
			switch victim {
			case "caller":
				cancel()
			case "controller":
				c.stop()
			case "agent":
				stopAgent()
			}
			select {
			case err := <-failed:
				if err == nil {
					t.Error("the deploy did not fail")
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the deploy does not end")
			}
			if victim == "controller" {
				c.startController()
			}
			time.Sleep(2 * time.Second)
			if workload := c.workload("shop"); workload.GetGeneration() != before || workload.GetImage() != good.GetImage() {
				t.Errorf("generation %d with %s", workload.GetGeneration(), workload.GetImage())
			}
			if victim == "agent" {
				return
			}
			// Nothing of the interrupted build blocks the next one.
			containers.SetHook("before", nil)
			c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
			next, _, err := c.deploy(t.Context(), c.admin, id, "", "next")
			if err != nil {
				t.Fatal(err)
			}
			c.runs(next.GetImage())
		})
	}
}

// TestImagesOfAnotherNode covers acceptance test B08 and the path from one node to the images on another.
func TestImagesOfAnotherNode(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch", keepsImages(t.TempDir()))
	loopback := runtime.Registry{Address: freeAddress(t), Password: "only for the runtime"}
	c.addNode("pi", func(options *agent.Options) { options.Registry = loopback })
	call := func(method, path, password, body string) (int, string) {
		request, err := http.NewRequest(method, "http://"+loopback.Address+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.SetBasicAuth("firekeeper", password)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return 0, err.Error()
		}
		defer response.Body.Close()
		content, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(content)
	}
	c.waitFor("pi reaches the images", func() bool { status, _ := call("GET", "/v2/", loopback.Password, ""); return status == http.StatusOK })
	if status, _ := call("GET", "/v2/", "a guess", ""); status != http.StatusUnauthorized {
		t.Errorf("another user of the host got %d", status)
	}
	image := `{"schemaVersion":2}`
	if status, text := call("PUT", "/v2/app/manifests/v1", loopback.Password, image); status != http.StatusCreated {
		t.Fatalf("push: %d %s", status, text)
	}
	if status, text := call("GET", "/v2/app/manifests/v1", loopback.Password, ""); status != http.StatusOK || text != image {
		t.Errorf("pull: %d %s", status, text)
	}
	// The images also stay available without the controller.
	c.stop()
	if status, text := call("GET", "/v2/app/manifests/v1", loopback.Password, ""); status != http.StatusOK || text != image {
		t.Errorf("pull without the controller: %d %s", status, text)
	}
}

// TestDeployWarnsAboutMemory covers a node that has room for one version of the app, but not for two.
func TestDeployWarnsAboutMemory(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch", keepsImages(t.TempDir()), func(options *agent.Options) { options.Host.MemoryBytes = 2 << 30 })
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, strings.Replace(appManifest("arch"), "64Mi", "600Mi", 1)); err != nil {
		t.Fatal(err)
	}
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	source := t.TempDir()
	deploy := func(content string) string {
		t.Helper()
		writeSource(t, source, content)
		output, err := line.command("deploy", "shop/web", source).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return string(output)
	}
	if output := deploy("one"); strings.Contains(output, "warning") {
		t.Errorf("the first version runs alone: %s", output)
	}
	if output := deploy("two"); !strings.Contains(output, "The new one can use 600 MiB, but arch has only 424 MiB left") {
		t.Errorf("no warning: %s", output)
	}
	smaller := strings.Replace(appManifest("arch"), "64Mi", "500Mi", 1)
	if _, err := c.apply(c.admin, smaller); err != nil {
		t.Fatal(err)
	}
	if output := deploy("three"); strings.Contains(output, "warning") {
		t.Errorf("both versions fit: %s", output)
	}
}

func writeSource(t *testing.T, directory, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, "Dockerfile"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
