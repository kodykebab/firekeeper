package tests

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestReroute changes the name of an app and opens it to the internet, and its container stays.
func TestReroute(t *testing.T) {
	c := newCluster(t)
	home, public := c.reserveAddress(), c.reserveAddress()
	arch, _ := c.addNode("arch", runsRouter(home), func(options *agent.Options) { options.PublicListeners = map[uint16]string{443: public} })
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	apply := func(manifest string, replaces bool) {
		t.Helper()
		plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: manifest}))
		if err != nil {
			t.Fatal(err)
		}
		if workload := plan.Msg.GetStacks()[0].GetWorkloads()[0]; workload.GetReplacesContainer() != replaces {
			t.Errorf("the plan says %v", workload)
		}
		if _, err := c.apply(c.admin, manifest); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	}
	first := routeManifest("notes", "arch", "notes.local")
	if _, err := c.apply(c.admin, first); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	id := c.workload("notes").GetId()
	arch.Serve(id, answerHTTP(id))
	container := arch.Of(id)[0].RuntimeID

	renamed := strings.Replace(first, "notes.local", "diary.local", 1)
	apply(renamed, false)
	c.waitForAnswer(home, "diary.local", id)
	if status, _ := visit(t, home, "notes.local"); status != http.StatusNotFound {
		t.Errorf("the old name answers %d", status)
	}
	open := strings.Replace(renamed, "port: 8080 }", "port: 8080, public_port: 443 }", 1)
	apply(open, false)
	c.waitForAnswer(public, "nas.example.ts.net", id)
	apply(renamed, false)
	c.waitFor("the app is private again", func() bool {
		status, _ := visit(t, public, "nas.example.ts.net")
		return status == http.StatusNotFound
	})
	if calls := arch.Calls(); !slices.Equal(calls, []string{"create", "start"}) || arch.Of(id)[0].RuntimeID != container {
		t.Errorf("the route changes caused %q", calls)
	}

	// Without a route, the container is no longer isolated, so it needs a new one.
	apply(manifestOf("notes", "arch", "web:1"), true)
	c.waitFor("the new container runs alone", func() bool {
		instances := arch.Of(id)
		return len(instances) == 1 && instances[0].RuntimeID != container
	})
}
