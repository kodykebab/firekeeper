package tests

import (
	"os"
	"path/filepath"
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

// onlyVolume returns the directory of the only volume of a stack.
func (c *cluster) onlyVolume(stack string) string {
	c.Helper()
	volumes := c.stack(stack).GetVolumes()
	if len(volumes) != 1 {
		c.Fatalf("the volumes of %s are %v", stack, volumes)
	}
	return volumes[0].GetDirectory()
}

func (c *cluster) isDeleted(directory string) {
	c.Helper()
	c.waitFor("the end of "+directory, func() bool {
		_, err := os.Stat(filepath.Dir(directory))
		return os.IsNotExist(err)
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
	_, _, err := c.setVariables(c.admin, "shop-pr-12", plainVariable("LEVEL", "debug"))
	wantCode(t, "a variable of a preview", err, connect.CodeInvalidArgument)
	real, copied := c.onlyVolume("shop"), c.onlyVolume("shop-pr-12")
	if real == copied {
		t.Fatalf("the preview uses the data in %s", real)
	}
	for directory, text := range map[string]string{real: "real", copied: "copied"} {
		if left, err := os.ReadDir(directory); err != nil || len(left) > 0 {
			t.Errorf("%s starts with %v, %v", directory, left, err)
		}
		if err := os.WriteFile(filepath.Join(directory, "note"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.addNode("attic")
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.admin.stacks().PlanMove(t.Context(), connect.NewRequest(&pb.PlanMoveRequest{Stack: "shop-pr-12", Node: "attic"})); err == nil || !strings.Contains(err.Error(), "stays on its node") {
		t.Errorf("a move of the preview: %v", err)
	}
	manifest, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop-pr-12"}))
	if err != nil {
		t.Fatal(err)
	}
	text := manifest.Msg.GetManifest()
	for _, wanted := range []string{"pull_request: 12", "secret: preview-db-password", "host: pr-12-shop.example.com", "db: started", "node: arch", "volume: data"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("the preview has no %q", wanted)
		}
	}
	for _, unwanted := range []string{"directory: /", "ports", "public_port", "report", "previews:"} {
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
	if text, err := os.ReadFile(filepath.Join(copied, "note")); string(text) != "copied" {
		t.Errorf("a new commit lost the data of the preview: %q, %v", text, err)
	}
	hub.propose(13, "open", "owner/shop", "1")
	c.stop()
	c.startController()
	c.previewRuns("shop-pr-13", "1111")
	hub.propose(14, "open", "owner/shop", "2")
	c.previewRuns("shop-pr-14", "2222")
	c.previewStops("shop-pr-12")
	closed := c.onlyVolume("shop-pr-14")
	if err := os.WriteFile(filepath.Join(closed, "note"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// The end of a pull request makes room, and the oldest one starts again.
	hub.propose(14, "closed", "owner/shop", "2")
	c.previewIsGone("shop-pr-14")
	c.previewRuns("shop-pr-12", "dddd")

	// A pull request that opens again gets a new preview, and never the old data.
	hub.propose(14, "open", "owner/shop", "2")
	c.previewRuns("shop-pr-14", "2222")
	if left, err := os.ReadDir(closed); err != nil || len(left) > 0 || c.onlyVolume("shop-pr-14") != closed {
		t.Errorf("the new preview starts with %v, %v", left, err)
	}
	c.previewStops("shop-pr-12")
	hub.propose(14, "closed", "owner/shop", "2")
	c.previewIsGone("shop-pr-14")
	c.previewRuns("shop-pr-12", "dddd")

	// A person removes a preview, and it stays away.
	stack := c.stack("shop-pr-13")
	removed := stack.GetVolumes()[0].GetDirectory()
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "shop-pr-13", Revision: stack.GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.previewIsGone("shop-pr-13")
	time.Sleep(500 * time.Millisecond)
	c.previewIsGone("shop-pr-13")
	c.isDeleted(removed)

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
	if text, err := os.ReadFile(filepath.Join(copied, "note")); string(text) != "copied" {
		t.Errorf("a stopped preview lost its data: %q, %v", text, err)
	}
	hub.propose(12, "closed", "owner/shop", "d")
	c.previewIsGone("shop-pr-12")
	c.isDeleted(copied)
	if text, err := os.ReadFile(filepath.Join(real, "note")); string(text) != "real" {
		t.Errorf("the end of a preview changed the data of the stack: %q, %v", text, err)
	}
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
