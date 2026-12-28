package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// TestBuildLimits covers acceptance test B36. The node has 8 GiB.
func TestBuildLimits(t *testing.T) {
	t.Parallel()
	c, id, containers, _ := newApp(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	set := func(want string, arguments ...string) {
		t.Helper()
		output, err := line.command(append([]string{"node", "build-limits", "arch"}, arguments...)...).CombinedOutput()
		if (err == nil) != (want == "The next builds") || !strings.Contains(string(output), want) {
			t.Errorf("%q: %v, %s", arguments, err, output)
		}
	}
	shows := func(want string) {
		t.Helper()
		if output, err := line.command("node", "show", "arch").CombinedOutput(); err != nil || !strings.Contains(string(output), want) {
			t.Errorf("no %q: %v, %s", want, err, output)
		}
	}
	builds := func(source, want string) {
		t.Helper()
		if _, log, err := c.deploy(t.Context(), c.admin, id, "", source); err != nil || !strings.Contains(log, want) {
			t.Errorf("no %q: %v, %s", want, err, log)
		}
	}
	shows("at most 30m0s and 4096 MiB (default)")
	builds("one", "with 4096 MiB")
	set("use --time", []string{}...)
	set("not a time", "--time", "30")
	set("not a size", "--memory", "4")
	set("between 1 second", "--time", "25h")
	set("at least 64 MiB", "--memory", "6Mi")
	set("only 8192 MiB", "--memory", "9Gi")
	set("The next builds", "--memory", "6Gi")
	set("The next builds", "--time", "2s")
	shows("at most 2s and 6144 MiB")

	// The limits survive a restart, and another connection of the agent does not replace them.
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	builds("two", "with 6144 MiB")
	containers.SetPlan(func(name string) fake.Outcome {
		if name == "build" {
			return fake.Outcome{Delay: time.Minute}
		}
		return fake.Outcome{}
	})
	before := c.workload("shop").GetGeneration()
	if _, _, err := c.deploy(t.Context(), c.admin, id, "", "slow"); err == nil || !strings.Contains(err.Error(), "took longer than 2s") {
		t.Errorf("a slow build: %v", err)
	}
	if generation := c.workload("shop").GetGeneration(); generation != before {
		t.Errorf("a build without a result made generation %d", generation)
	}
	containers.SetPlan(nil)
	set("The next builds", "--time", "default")
	shows("at most 30m0s and 6144 MiB")
	builds("three", "with 6144 MiB")

	_, err := c.deviceWith(pb.Role_ROLE_OPERATOR).nodes().SetBuildLimits(t.Context(), connect.NewRequest(&pb.SetBuildLimitsRequest{Change: change(), Id: "arch", Time: durationpb.New(time.Hour)}))
	wantCode(t, "an operator", err, connect.CodePermissionDenied)
}
