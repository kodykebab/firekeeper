package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestPublicStack checks that a public app takes the local network from the other containers of its stack too.
func TestPublicStack(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch", runsRouter(c.reserveAddress()))
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	db := "  db:\n    container: { image: db:1, memory: 64Mi }\n"
	lights := "  lights:\n    container: { image: lights:1, memory: 64Mi, lan: true }\n"
	private := routeManifest("notes", "arch", "notes.local") + db + lights
	public := strings.Replace(private, "port: 8080 }", "port: 8080, public_port: 443 }", 1)
	apply := func(manifest string) {
		t.Helper()
		if _, err := c.apply(c.admin, manifest); err != nil {
			t.Fatal(err)
		}
	}
	workloads := func() map[string]*pb.Workload {
		t.Helper()
		response, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "notes"}))
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]*pb.Workload{}
		for _, workload := range response.Msg.GetStack().GetWorkloads() {
			found[workload.GetName()] = workload
		}
		return found
	}
	want := func(when string, isolated map[string]bool) {
		t.Helper()
		for name, workload := range workloads() {
			if workload.GetIsolated() != isolated[name] {
				t.Errorf("%s: %s is isolated: %t", when, name, workload.GetIsolated())
			}
		}
	}

	apply(private)
	want("private", map[string]bool{"web": true})
	web := workloads()["web"].GetGeneration()

	plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: public}))
	if err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(plan.Msg.GetStacks()[0].GetWarnings(), "\n")
	if !strings.Contains(warnings, "notes/lights can connect to your local network") || strings.Contains(warnings, "notes/db") {
		t.Errorf("the plan says %q", warnings)
	}
	for _, workload := range plan.Msg.GetStacks()[0].GetWorkloads() {
		if workload.GetName() == "db" && (!workload.GetReplacesContainer() || strings.Join(workload.GetFields(), " ") != "container.isolate") {
			t.Errorf("the plan for the database is %v", workload)
		}
	}
	apply(public)
	want("public", map[string]bool{"web": true, "db": true})
	generation := workloads()["db"].GetGeneration()
	apply(public)
	if again := workloads()["db"].GetGeneration(); again != generation {
		t.Errorf("a second apply changes the database from generation %d to %d", generation, again)
	}

	// The public app is not in this manifest, so it stays public.
	apply("apiVersion: firekeeper/v1\nkind: Stack\nname: notes\nnode: arch\nworkloads:\n" + db)
	want("public app left out", map[string]bool{"web": true, "db": true})

	apply(private)
	want("private again", map[string]bool{"web": true})
	if again := workloads()["web"].GetGeneration(); again != web+2 {
		t.Errorf("the app went from generation %d to %d", web, again)
	}
}
