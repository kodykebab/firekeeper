package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func withCommand(manifest string) string {
	return strings.Replace(manifest, "build: {", "build: { before_deploy: { run: [migrate], timeout: 30s }, ", 1)
}

func (c *cluster) commandRunning(containers *fake.Containers, id string) string {
	c.Helper()
	var command string
	c.waitFor("the app node runs the command", func() bool {
		history := c.history(c.admin, id)
		if len(history) == 0 || history[0].GetBeforeDeploy() != "running" {
			return false
		}
		command = id + ".before." + history[0].GetId()
		got := containers.Of(command)
		return len(got) == 1 && got[0].State == model.ObservedRunning
	})
	return command
}

func TestBeforeDeploy(t *testing.T) {
	c, id, containers, _ := newApp(t)
	first, _, err := c.deploy(t.Context(), c.admin, id, "", "one")
	if err != nil {
		t.Fatal(err)
	}
	c.runs(first.GetImage())
	if _, err := c.apply(c.admin, withCommand(appManifest("arch"))); err != nil {
		t.Fatal(err)
	}
	c.runs(first.GetImage())
	builder, _ := c.addNode("builder")
	c.waitForNode("builder", pb.Connectivity_CONNECTIVITY_ONLINE)
	old := c.workload("shop").GetStatus().GetRuntimeId()
	for _, code := range []int{7, 0} {
		done := make(chan error, 1)
		go func() { _, _, err := c.deploy(t.Context(), c.admin, id, "builder", "two"); done <- err }()
		command := c.commandRunning(containers, id)
		if len(builder.Of(command)) != 0 || len(containers.Of(id)) != 1 || containers.Of(id)[0].RuntimeID != old {
			t.Fatal("the command ran on the wrong node or replaced the app")
		}
		containers.End(command, code)
		select {
		case err = <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("no command result")
		}
		if len(containers.Of(command)) != 0 {
			t.Fatal("left the command container")
		}
		if code != 0 {
			if err == nil || !strings.Contains(err.Error(), "exit code 7") || c.history(c.admin, id)[0].GetBeforeDeploy() != "failed" {
				t.Fatalf("failure: %v", err)
			}
			c.runs(first.GetImage())
		} else if err != nil {
			t.Fatal(err)
		}
	}
	image := c.workload("shop").GetImage()
	if image == first.GetImage() || c.history(c.admin, id)[0].GetBeforeDeploy() != "succeeded" {
		t.Fatal("missing successful command or image")
	}
	c.runs(image)
	again, _, err := c.deploy(t.Context(), c.admin, id, "builder", "two")
	if err != nil || again.GetCommandSucceeded() || len(again.GetJobIds()) > 0 {
		t.Fatalf("repeated command for the current image: %v, %v", again, err)
	}
	target := &pb.Target{WorkloadId: id, ExpectedGeneration: c.workload("shop").GetGeneration()}
	if _, err := c.admin.deploys().Rollback(t.Context(), connect.NewRequest(&pb.RollbackRequest{Change: change(), Target: target})); err != nil {
		t.Fatal(err)
	}
	c.runs(first.GetImage())
}

func TestBeforeDeployControllerRestart(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	if _, err := c.apply(c.admin, withCommand(repositoryManifest("main"))); err != nil {
		t.Fatal(err)
	}
	id := c.workload("shop").GetId()
	command := c.commandRunning(containers, id)
	c.stop()
	containers.End(command, 0)
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.commitIs("aaaa", "may have run")
	hub.push("b", map[string]string{"app/Dockerfile": "two"})
	time.Sleep(500 * time.Millisecond)
	if got := c.history(c.admin, id); len(got) != 1 || got[0].GetBeforeDeploy() != "unknown" || c.workload("shop").GetImage() != "" {
		t.Fatalf("automatic retry after restart: %v", got)
	}
	c.buildCommit()
	next := c.commandRunning(containers, id)
	containers.End(next, 0)
	c.commitIs("bbbb", "")
}

func TestBeforeDeployPreview(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	c.setSecret("preview-key")
	c.setSecret("key")
	manifest := strings.Replace(withCommand(repositoryManifest("main")), "workloads:", "previews: 1\nworkloads:", 1)
	manifest = strings.Replace(manifest, "memory: 64Mi", "memory: 64Mi, env: { KEY: { secret: key } }", 1)
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	id := c.workload("shop").GetId()
	command := c.commandRunning(containers, id)
	if containers.Environment(command)["KEY"] != "value of key" {
		t.Error("missing app environment")
	}
	containers.End(command, 0)
	c.commitIs("aaaa", "")
	hub.propose(9, "open", "owner/shop", "c")
	c.waitFor("preview", func() bool { return c.previews()["shop-pr-9"] != nil })
	preview := c.workload("shop-pr-9").GetId()
	command = c.commandRunning(containers, preview)
	if containers.Environment(command)["KEY"] != "value of preview-key" {
		t.Error("wrong preview environment")
	}
	containers.End(command, 0)
	c.waitFor("preview image", func() bool { return c.workload("shop-pr-9").GetImage() != "" })
}

func TestHostBeforeDeploy(t *testing.T) {
	h := newHost(t)
	h.setSecret("key")
	volume, _ := h.volume()
	h.applyWorkloads(volume, `  web:
    container:
      memory: 32Mi
      init: true
      env: { KEY: { secret: key } }
      mounts: [{ volume: data, path: /data }]
      build:
        before_deploy:
          run: [sh, -ec, 'test "$KEY" = "value of key"; test ! -d /data; if grep -q bad /www/index.html; then test "$(wget -qO- http://web/)" = old; sleep 2; exit 9; fi']
    health: { http: { port: 80, path: / }, interval: 1s }
`)
	id := h.only().GetId()
	first, log, err := h.deploy(t.Context(), h.admin, id, "", webSource(t, "old", serveWeb))
	if err != nil || !first.GetCommandSucceeded() || len(first.GetJobIds()) != 1 {
		t.Fatalf("first: %v %v %s", first, err, log)
	}
	if state := h.finished(first.GetJobIds()[0], time.Minute); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Fatal(state)
	}
	h.wantAnswer(id, "old")
	old := h.only().GetStatus().GetRuntimeId()
	source := webSource(t, "bad", serveWeb)
	done := make(chan error, 1)
	go func() { _, _, err := h.deploy(t.Context(), h.admin, id, "", source); done <- err }()
	h.waitUntil("the new command", time.Now().Add(time.Minute), func() bool {
		items := h.history(h.admin, id)
		return len(items) > 1 && items[0].GetBeforeDeploy() == "running"
	})
	h.wantAnswer(id, "old")
	select {
	case err = <-done:
		if err == nil || !strings.Contains(err.Error(), "exit code 9") {
			t.Fatalf("command: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the command did not finish")
	}
	h.wantAnswer(id, "old")
	if current := h.only(); current.GetStatus().GetRuntimeId() != old || current.GetImage() != first.GetImage() {
		t.Fatal("failure replaced the old app")
	}
}

func TestBeforeDeployChecksChange(t *testing.T) {
	c, hub, containers := newGitHub(t)
	c.connectGitHub()
	hub.results("a", "completed", "success")
	if _, err := c.apply(c.admin, withChecks(withCommand(repositoryManifest("main")), "1h")); err != nil {
		t.Fatal(err)
	}
	id := c.workload("shop").GetId()
	command := c.commandRunning(containers, id)
	hub.results("a", "in_progress", "success")
	containers.End(command, 0)
	c.commitIs("aaaa", "Check for database changes")
	hub.results("a", "completed", "success")
	time.Sleep(500 * time.Millisecond)
	if items := c.history(c.admin, id); len(items) != 1 || items[0].GetBeforeDeploy() != "succeeded" || items[0].GetImage() != "" || items[0].GetState() != pb.DeployState_DEPLOY_STATE_FAILED {
		t.Fatalf("repeated the command or switched after a rerun: %v", items)
	}
}

func TestBeforeDeployRepeatedRequest(t *testing.T) {
	c, id, containers, _ := newApp(t)
	if _, err := c.apply(c.admin, withCommand(appManifest("arch"))); err != nil {
		t.Fatal(err)
	}
	start := &pb.DeployStart{Change: change(), WorkloadId: id}
	run := func() error {
		stream := c.admin.deploys().Deploy(t.Context())
		defer stream.CloseResponse()
		if err := stream.Send(&pb.DeployRequest{Start: start}); err != nil {
			return err
		}
		if _, err := stream.Receive(); err != nil {
			return err
		}
		if err := stream.Send(&pb.DeployRequest{Archive: []byte("one")}); err != nil {
			return err
		}
		stream.CloseRequest()
		for {
			reply, err := stream.Receive()
			if err != nil || reply.GetResult() != nil {
				return err
			}
		}
	}
	done := make(chan error, 1)
	go func() { done <- run() }()
	command := c.commandRunning(containers, id)
	containers.End(command, 1)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "exit code 1") {
		t.Fatalf("first run: %v", err)
	}
	go func() { done <- run() }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "already started") {
			t.Fatalf("second run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a repeated request started another command")
	}
}
