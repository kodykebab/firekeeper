package tests

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestCall wakes a workload at a set time and shows that its answer is an error.
func TestCall(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	settings := "    idle: { freeze_after: 10s }\n    calls: [{ path: /cleanup, port: 8080, schedule: \"%s\" }]\n"
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+fmt.Sprintf(settings, "0 3 1 1 *")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	id := c.workload("notes").GetId()
	requests := make(chan string, 10)
	arch.Serve(id, func(connection net.Conn) {
		defer connection.Close()
		if request, err := http.ReadRequest(bufio.NewReader(connection)); err == nil {
			requests <- request.Method + " " + request.URL.Path
			fmt.Fprint(connection, "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\n\r\n")
		}
	})
	before := arch.Of(id)[0].RuntimeID
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+fmt.Sprintf(settings, "* * * * *")); err != nil {
		t.Fatal(err)
	}
	c.waitUntil("the call fails", time.Now().Add(110*time.Second), func() bool {
		return strings.Contains(c.eventText("call.failed"), "/cleanup failed: it answered with status 500")
	})
	if request := <-requests; request != "POST /cleanup" {
		t.Errorf("the app got %s", request)
	}
	if after := arch.Of(id)[0].RuntimeID; after != before {
		t.Error("a new schedule replaced the container")
	}
	output, err := c.commandLine(pb.Role_ROLE_VIEWER).command("show", "notes/web").CombinedOutput()
	if err != nil || !strings.Contains(string(output), "Call /cleanup") || !strings.Contains(string(output), "FAILED: it answered with status 500") {
		t.Errorf("%v: %s", err, output)
	}
}
