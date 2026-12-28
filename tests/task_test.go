package tests

import (
	"strings"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestTask follows the runs of a task through the CLI, the events and the messages.
func TestTask(t *testing.T) {
	c := newCluster(t)
	c.stop()
	c.configuration.MessageDelay = 400 * time.Millisecond
	c.startController()
	containers, _ := c.addNode("arch")
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(want string, arguments ...string) {
		t.Helper()
		if output, _ := line.command(arguments...).CombinedOutput(); !strings.Contains(string(output), want) {
			t.Errorf("%v: want %q in %s", arguments, want, output)
		}
	}
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "example/report")+"    task: { schedule: \"0 3 1 1 *\", timeout: 10m }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_READY)
	id := c.workload("notes").GetId()
	if containers := containers.Of(id); len(containers) != 0 {
		t.Errorf("the task ran at once: %+v", containers)
	}
	run("0 3 1 1 *", "show", "notes/web")

	run("", "run", "notes/web")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	containers.End(id, 4)
	c.waitForSummary("notes", pb.Summary_SUMMARY_FAILED)
	run("it ended with status 4", "ps")
	c.waitFor("the event", func() bool { return strings.Contains(c.eventText("task.failed"), "status 4") })
	run("", "restart", "notes") // a restart of the stack is no run
	time.Sleep(300 * time.Millisecond)
	c.waitForSummary("notes", pb.Summary_SUMMARY_FAILED)

	run("", "run", "notes/web")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	containers.End(id, 0)
	c.waitForSummary("notes", pb.Summary_SUMMARY_READY)
	c.waitFor("the event", func() bool { return c.eventText("task.succeeded") != "" })
	run("complete", "show", "notes/web")
	run("a warning", "logs", "notes/web")

	run("", "stop", "notes")
	run("Use start", "run", "notes/web")
	c.waitForSummary("notes", pb.Summary_SUMMARY_STOPPED)
}
