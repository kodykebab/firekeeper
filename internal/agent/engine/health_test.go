package engine

import (
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func checked(kind model.HealthKind, restart bool) func(*model.Intent) {
	return func(intent *model.Intent) {
		intent.RestartOnUnhealthy = restart
		intent.Health = &model.HealthCheck{
			Kind: kind, Port: 80, Path: "/", Interval: model.Duration(15 * time.Second), Timeout: model.Duration(2 * time.Second), Failures: 3,
		}
	}
}

func (n *node) wantHealth(when, name string, want model.Health) {
	n.t.Helper()
	if got := n.status(name).Health; got != want {
		n.t.Errorf("%s: %s is %q, want %q", when, name, got, want)
	}
}

// TestUnhealthyRestart covers acceptance test A26 with real checks.
func TestUnhealthyRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.ServeHTTP("web", 200)
		n.want("web", checked(model.HealthHTTP, true))
		time.Sleep(5 * time.Second)
		n.wantHealth("after the start", "web", model.HealthHealthy)
		first := n.runtime.Of("web")[0]

		n.runtime.ServeHTTP("web", 500)
		time.Sleep(29 * time.Second)
		n.wantHealth("after two failures", "web", model.HealthHealthy)
		time.Sleep(20 * time.Second)
		second := n.runtime.Of("web")[0]
		if second.RuntimeID != first.RuntimeID || !second.StartedAt.After(first.StartedAt) {
			t.Fatalf("the same container did not start again: %+v", second)
		}
		n.wantHealth("after the restart", "web", model.HealthUnknown)
		time.Sleep(5 * time.Minute)
		if last := n.runtime.Of("web")[0]; !last.StartedAt.Equal(second.StartedAt) {
			t.Error("a container that was never healthy in this run was restarted")
		}
		n.wantHealth("a check that never passed", "web", model.HealthUnhealthy)
		n.checkRunning("web")
	})
}

func TestUnhealthyStaysWithoutPermission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.runtime.Serve("web", func(connection net.Conn) { connection.Close() })
		n.want("web", checked(model.HealthTCP, false))
		time.Sleep(5 * time.Second)
		n.wantHealth("a TCP check", "web", model.HealthHealthy)
		first := n.runtime.Of("web")[0]
		n.runtime.Serve("web", nil)
		time.Sleep(10 * time.Minute)
		n.wantHealth("a refused connection", "web", model.HealthUnhealthy)
		if last := n.runtime.Of("web")[0]; !last.StartedAt.Equal(first.StartedAt) {
			t.Error("the container was restarted")
		}
	})
}

// The fact that a run was healthy must survive a restart of the agent.
func TestHealthyRunSurvivesTheAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.runtime.ServeHTTP("web", 200)
		n.want("web", checked(model.HealthHTTP, true))
		time.Sleep(5 * time.Second)
		first := n.runtime.Of("web")[0]
		n.kill()
		n.runtime.ServeHTTP("web", 500)
		n.start()
		time.Sleep(time.Minute)
		if last := n.runtime.Of("web")[0]; !last.StartedAt.After(first.StartedAt) {
			t.Error("the unhealthy container was not restarted")
		}
		n.checkRunning("web")
	})
}

func TestDependencyWaitsForHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("db", checked(model.HealthTCP, false))
		n.want("web", func(intent *model.Intent) {
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionHealthy}
		})
		time.Sleep(time.Minute)
		if status := n.status("web"); status.Reason != model.ReasonDependency || status.State != model.ObservedMissing {
			t.Errorf("web did not wait: %+v", status)
		}
		n.runtime.Serve("db", func(connection net.Conn) { connection.Close() })
		time.Sleep(16 * time.Second)
		n.checkRunning("web")
	})
}

func TestAwaitHealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("db", checked(model.HealthTCP, false))
		n.want("web", keep)
		time.Sleep(time.Second)
		if err := n.engine.AwaitHealthy(t.Context(), "web"); err != nil {
			t.Errorf("without a check: %v", err)
		}
		if err := n.engine.AwaitHealthy(t.Context(), "db"); err == nil {
			t.Error("a database that never answers is ready")
		}
		start := time.Now()
		time.AfterFunc(20*time.Second, func() { n.runtime.Serve("db", func(connection net.Conn) { connection.Close() }) })
		if err := n.engine.AwaitHealthy(t.Context(), "db"); err != nil || time.Since(start) < 20*time.Second {
			t.Errorf("%v after %s", err, time.Since(start))
		}
	})
}

func TestPrunedImageComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", keep)
		time.Sleep(time.Second)
		digest := n.runtime.Of("web")[0].ImageDigest
		n.want("web", stopped)
		time.Sleep(time.Second)
		n.runtime.Vanish("web")
		n.runtime.PruneImages()
		n.want("web", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(10 * time.Second)
		n.checkRunning("web")
		if got := n.runtime.Of("web")[0].ImageDigest; got != digest {
			t.Errorf("the image changed from %s to %s", digest, got)
		}
	})
}
