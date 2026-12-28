package engine

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

func version(image string) func(*model.Intent) {
	return func(intent *model.Intent) {
		intent.Container.Image = image
		intent.Health = &model.HealthCheck{Kind: model.HealthTCP, Port: 80, Interval: model.Duration(time.Second), Timeout: model.Duration(time.Second), Failures: 3}
	}
}

// answers connects through the agent, as a device does, and returns the container that it reached.
func (n *node) answers(name string) string {
	n.t.Helper()
	connection, err := n.engine.Dial(n.t.Context(), name, 80)
	if err != nil {
		n.t.Fatalf("the workload does not answer: %v", err)
	}
	defer connection.Close()
	return n.status(name).Instance.RuntimeID
}

// TestFailedVersion covers acceptance test B06: a version that never becomes healthy does not
// replace the old one, also after a restart of the host.
func TestFailedVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.runtime.Serve("web", func(connection net.Conn) { io.Copy(io.Discard, connection); connection.Close() })
		n.want("web", version("example/web:1"))
		time.Sleep(5 * time.Second)
		old := n.answers("web")

		n.runtime.Break("example/web:2")
		n.want("web", version("example/web:2"))
		for range int(planner.SwitchTimeout/time.Second) + 10 {
			time.Sleep(time.Second)
			if got := n.answers("web"); got != old {
				t.Fatalf("%s answers during the switch, not %s", got, old)
			}
		}
		n.checkKept(old)

		n.kill()
		n.runtime.Crash("web") // the host stopped
		n.start()
		time.Sleep(time.Minute)
		n.checkKept(old)

		n.want("web", version("example/web:3"))
		time.Sleep(10 * time.Second)
		n.checkRunning("web")
	})
}

func (n *node) checkKept(old string) {
	n.t.Helper()
	status := n.status("web")
	if !status.Blocked || status.Reason != model.ReasonVersionFailed || status.State != model.ObservedRunning || status.Instance.RuntimeID != old || status.FailedID == "" || status.FailedID == old {
		n.t.Fatalf("status %+v", status)
	}
	if got := n.answers("web"); got != old {
		n.t.Fatalf("%s answers, not %s", got, old)
	}
	n.checkRules()
}

// TestSwitchWithoutGap opens a connection every 100 ms while a good version replaces the old one.
func TestSwitchWithoutGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.Serve("web", func(connection net.Conn) { io.Copy(io.Discard, connection); connection.Close() })
		n.want("web", version("example/web:1"))
		time.Sleep(5 * time.Second)
		n.want("web", version("example/web:2"))
		for range 100 {
			n.answers("web")
			time.Sleep(100 * time.Millisecond)
		}
		n.checkRunning("web")
	})
}
