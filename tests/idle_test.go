package tests

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (c *cluster) idle(from device) []*pb.IdleWorkload {
	c.Helper()
	response, err := from.metrics().ListIdle(c.Context(), connect.NewRequest(&pb.ListIdleRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetWorkloads()
}

// TestIdleView checks that a wake reaches the controller once, also after a new session.
func TestIdleView(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	c.running("shop")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	if list := c.idle(c.admin); len(list) != 1 || list[0].GetWorkload().GetStack() != "notes" || list[0].GetWakes() != 0 || list[0].GetWakeP50() != nil {
		t.Fatalf("before a wake: %v", list)
	}
	id := c.workload("notes").GetId()
	arch.Serve(id, answerWith(id))
	c.openTunnel(c.admin, id).Close()
	woke := func() bool { return c.idle(c.admin)[0].GetWakes() == 1 }
	c.waitLong("the wake arrives", woke)
	first := c.idle(c.admin)[0]
	if took := first.GetWakeP50().AsDuration(); took <= 0 || took > 10*time.Second || first.GetWakeP95().AsDuration() != took {
		t.Errorf("%v", first)
	}

	output, err := c.commandLine(pb.Role_ROLE_VIEWER).command("idle", "--days", "1").CombinedOutput()
	if t.Logf("%s", output); err != nil || !strings.Contains(string(output), "notes/web") || strings.Contains(string(output), "shop") {
		t.Errorf("fk idle: %v", err)
	}

	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	time.Sleep(3 * time.Second) // the agent sends the wake again
	if !woke() {
		t.Errorf("after a new session: %v", c.idle(c.admin))
	}
	_, err = c.admin.metrics().ListIdle(t.Context(), connect.NewRequest(&pb.ListIdleRequest{Period: durationpb.New(91 * 24 * time.Hour)}))
	wantCode(t, "91 days", err, connect.CodeInvalidArgument)
}
