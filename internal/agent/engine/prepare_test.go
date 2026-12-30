package engine

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func commandApp(intent *model.Intent) {
	intent.Container.Build = &model.Build{BeforeDeploy: &model.DeployCommand{Run: []string{"migrate"}, Timeout: model.Duration(10 * time.Second)}}
}

func TestPrepareAfterLostReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", commandApp)
		time.Sleep(time.Second)
		old := n.status("web").Instance.RuntimeID
		n.runtime.SetPlan(func(name string) fake.Outcome { return fake.Outcome{LoseReply: name == "start" || name == "delete"} })
		start := func() {
			n.engine.Prepare("web", n.intents["web"].Generation, "once", model.BuiltImage("web", "sha256:new"))
		}
		start()
		time.Sleep(time.Second)
		const command = "web.before.once"
		if got := n.runtime.Of(command); len(got) != 1 || got[0].State != model.ObservedRunning {
			t.Fatalf("command: %v, app: %+v", got, n.status("web"))
		}
		n.kill()
		n.start()
		time.Sleep(time.Second)
		start()
		n.runtime.End(command, 0)
		time.Sleep(2 * time.Second)
		start()
		time.Sleep(time.Second)
		if got := n.status("web"); got.PreparationResult != "success" || got.Instance.RuntimeID != old || len(n.runtime.Of(command)) != 0 {
			t.Fatalf("after restart: %+v", got)
		}
		if calls := strings.Join(n.runtime.Calls(), ","); strings.Count(calls, "start") != 2 {
			t.Fatalf("replayed command: %s", calls)
		}
		n.checkRules()
	})
}

func TestPrepareTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", commandApp)
		time.Sleep(time.Second)
		const command = "web.before.slow"
		n.runtime.SetIgnoreStop(command)
		n.engine.Prepare("web", n.intents["web"].Generation, "slow", model.BuiltImage("web", "sha256:new"))
		time.Sleep(time.Minute)
		if current := n.runtime.Of(command); len(current) != 1 || current[0].State != model.ObservedRunning {
			t.Fatal("forced a stop")
		}
		if got := n.status("web"); got.Operation != "slow" || got.PreparationResult != "" {
			t.Fatalf("forgot a running command: %+v", got)
		}
		n.runtime.End(command, 0)
		time.Sleep(time.Second)
		if got := n.status("web").PreparationResult; got != "timed out" {
			t.Fatalf("accepted a late success: %q", got)
		}
		n.checkRunning("web")
	})
}
