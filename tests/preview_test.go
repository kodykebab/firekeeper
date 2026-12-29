package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const previewedShop = `apiVersion: firekeeper/v1
kind: Stack
name: shop
node: arch
previews: 2
volumes: { data: {} }
workloads:
  db:
    container:
      image: example/db:1
      memory: 64Mi
      env: { PASSWORD: { secret: db-password } }
      mounts: [{ volume: data, path: /data }]
      ports: [{ container: 5432, host: 5432 }]
    health: { tcp: 5432 }
  report:
    container: { image: example/report:1, memory: 64Mi }
    task: { schedule: "30 3 * * *" }
  web:
    container: { build: { github: owner/shop, branch: main, directory: app }, memory: 64Mi }
    depends_on: { db: started }
    route: { host: shop.example.com, port: 8080, public_port: 443 }
`

func (c *cluster) setSecret(name string) {
	c.Helper()
	if _, err := c.admin.secrets().Set(c.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: name, Value: []byte("value of " + name)})); err != nil {
		c.Fatal(err)
	}
}

// previews returns the previews of shop by name.
func (c *cluster) previews() map[string]*pb.Preview {
	c.Helper()
	found := map[string]*pb.Preview{}
	for _, preview := range c.stack("shop").GetPreviews() {
		found[preview.GetStack()] = preview
	}
	return found
}

// previewRuns waits until the app of the preview runs the commit.
func (c *cluster) previewRuns(stack, commit string) {
	c.Helper()
	c.waitFor(stack+" runs "+commit, func() bool {
		response, err := c.admin.stacks().Get(c.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
		if err != nil || len(response.Msg.GetStack().GetWorkloads()) != 2 {
			return false
		}
		web := response.Msg.GetStack().GetWorkloads()[1]
		list, err := c.admin.deploys().List(c.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: web.GetId()}))
		return err == nil && strings.HasPrefix(list.Msg.GetCommit().GetId(), commit) && web.GetSummary() == pb.Summary_SUMMARY_RUNNING
	})
}

func (c *cluster) previewStops(stack string) {
	c.Helper()
	c.waitFor(stack+" stops", func() bool {
		for _, workload := range c.stack(stack).GetWorkloads() {
			if workload.GetSummary() != pb.Summary_SUMMARY_STOPPED {
				return false
			}
		}
		return c.previews()[stack].GetClosed()
	})
}

func (c *cluster) previewIsGone(stack string) {
	c.Helper()
	c.waitFor(stack+" is gone", func() bool {
		_, err := c.admin.stacks().Get(c.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
		return connect.CodeOf(err) == connect.CodeNotFound && c.previews()[stack] == nil
	})
}

func TestPreviews(t *testing.T) {
	c, hub, _ := newGitHub(t)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	hub.propose(7, "open", "stranger/shop", "e") // its author has no rights on the repository
	hub.propose(12, "open", "owner/shop", "c")
	c.setSecret("db-password")
	if _, err := c.apply(c.admin, previewedShop); err != nil {
		t.Fatal(err)
	}
	// The preview must not get the real secret, and somebody must choose another one.
	c.waitFor("the missing secret", func() bool {
		return strings.Contains(c.previews()["shop-pr-12"].GetProblem(), "needs the secret preview-db-password")
	})
	c.setSecret("preview-db-password")
	c.previewRuns("shop-pr-12", "cccc")
	manifest, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop-pr-12"}))
	if err != nil {
		t.Fatal(err)
	}
	text := manifest.Msg.GetManifest()
	for _, wanted := range []string{"pull_request: 12", "secret: preview-db-password", "host: pr-12-shop.example.com", "db: started", "node: arch"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("the preview has no %q", wanted)
		}
	}
	for _, unwanted := range []string{"volume", "ports", "public_port", "report", "previews:"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the preview has %q", unwanted)
		}
	}
	if c.stack("shop-pr-12").GetPreviewOf() != "shop" || len(c.previews()) != 1 {
		t.Errorf("previews %v", c.previews())
	}

	// A new commit, more pull requests than previews, and a restart.
	hub.propose(12, "open", "owner/shop", "d")
	c.previewRuns("shop-pr-12", "dddd")
	hub.propose(13, "open", "owner/shop", "1")
	c.stop()
	c.startController()
	c.previewRuns("shop-pr-13", "1111")
	hub.propose(14, "open", "owner/shop", "2")
	c.previewRuns("shop-pr-14", "2222")
	c.previewStops("shop-pr-12")

	// The end of a pull request makes room, and the oldest one starts again.
	hub.propose(14, "closed", "owner/shop", "2")
	c.previewIsGone("shop-pr-14")
	c.previewRuns("shop-pr-12", "dddd")

	// A pull request that opens again gets a new preview.
	hub.propose(14, "open", "owner/shop", "2")
	c.previewRuns("shop-pr-14", "2222")
	c.previewStops("shop-pr-12")
	hub.propose(14, "closed", "owner/shop", "2")
	c.previewIsGone("shop-pr-14")
	c.previewRuns("shop-pr-12", "dddd")

	// A person removes a preview, and it stays away.
	stack := c.stack("shop-pr-13")
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "shop-pr-13", Revision: stack.GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.previewIsGone("shop-pr-13")
	time.Sleep(500 * time.Millisecond)
	c.previewIsGone("shop-pr-13")

	// A change of the stack reaches its previews, and without the setting they stop.
	if _, err := c.apply(c.admin, strings.Replace(previewedShop, "memory: 64Mi }\n    depends_on", "memory: 96Mi }\n    depends_on", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the new limit", func() bool {
		manifest, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop-pr-12"}))
		return err == nil && strings.Contains(manifest.Msg.GetManifest(), "96Mi")
	})
	if _, err := c.apply(c.admin, strings.Replace(previewedShop, "previews: 2\n", "", 1)); err != nil {
		t.Fatal(err)
	}
	c.previewStops("shop-pr-12")
	hub.propose(12, "closed", "owner/shop", "d")
	c.previewIsGone("shop-pr-12")
	if web := c.stack("shop").GetWorkloads()[2]; web.GetDesired() != pb.DesiredState_DESIRED_STATE_RUNNING {
		t.Error("the end of the previews stopped the stack itself")
	}
}

func TestPreviewOfTheName(t *testing.T) {
	c, hub, _ := newGitHub(t)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, manifestOf("shop-pr-12", "arch", "mine:1")); err != nil {
		t.Fatal(err)
	}
	hub.propose(12, "open", "owner/shop", "c")
	if _, err := c.apply(c.admin, strings.Replace(repositoryManifest("main"), "workloads:", "previews: 1\nworkloads:", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the used name", func() bool {
		return strings.Contains(c.previews()["shop-pr-12"].GetProblem(), "another stack has the name")
	})
	hub.propose(12, "closed", "owner/shop", "c")
	c.waitFor("the end of the preview", func() bool { return len(c.previews()) == 0 })
	if mine := c.workload("shop-pr-12"); mine.GetDesired() != pb.DesiredState_DESIRED_STATE_RUNNING {
		t.Error("the stack of a person stopped")
	}
}
