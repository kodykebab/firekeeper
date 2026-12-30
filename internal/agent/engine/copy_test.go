package engine

import (
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestTryCopies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("web", func(intent *model.Intent) {
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionHealthy}
		})
		if ready, err := n.engine.HasImages(t.Context(), n.intents["web"].Stack); err != nil || ready {
			t.Errorf("a copy can start before the image is here: %v", err)
		}
		n.want("db", checked(model.HealthTCP, false))
		n.runtime.Serve("db", func(connection net.Conn) { connection.Close() })
		time.Sleep(time.Minute)
		n.checkRunning("web")
		if ready, err := n.engine.HasImages(t.Context(), n.intents["web"].Stack); err != nil || !ready {
			t.Errorf("a copy cannot start: %v", err)
		}
		try := func() (time.Duration, error) {
			start := time.Now()
			err := n.engine.TryCopies(t.Context(), n.intents["web"].Stack, func(volume model.Volume) model.Volume { return volume })
			if removeErr := n.runtime.RemoveCopies(t.Context()); removeErr != nil {
				t.Error(removeErr)
			}
			return time.Since(start), err
		}
		n.runtime.BreakCopies("db", 1)
		if took, err := try(); err != nil || took < copyPause+copyPeriod {
			t.Errorf("web did not wait for db: %s, %v", took, err)
		}
		n.runtime.BreakCopies("web", copyRestarts)
		if _, err := try(); err != nil {
			t.Errorf("a copy that ends first and works later: %v", err)
		}
		n.runtime.BreakCopies("web", copyRestarts+1)
		if _, err := try(); err == nil || !strings.Contains(err.Error(), "web: it ended with status 1") {
			t.Errorf("a copy that never works: %v", err)
		}
		n.checkRules()
	})
}

func TestStartTestDatabases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		database := func(name string) model.Intent {
			return model.Intent{WorkloadID: name, Stack: "elsewhere", Name: name, Desired: model.DesiredRunning, Container: &model.Container{
				Image: "docker.io/library/" + name, Environment: map[string]model.Value{"PASSWORD": {Secret: "password"}},
			}}
		}
		synctest.Wait() // for the start of the engine
		secrets := map[string]model.Secret{"password": {Name: "password", Value: []byte("new")}}
		if err := n.engine.StartTestDatabases(t.Context(), []model.Intent{database("one"), database("two")}, secrets); err != nil {
			t.Fatal(err)
		}
		started := n.runtime.TakeTestDatabases()
		if len(started) != 2 || started[0].Environment["PASSWORD"] != "new" {
			t.Errorf("the databases are %v", started)
		}
		n.runtime.BreakCopies("three", copyRestarts+1)
		if err := n.engine.StartTestDatabases(t.Context(), []model.Intent{database("three")}, secrets); err == nil || !strings.Contains(err.Error(), "three: it ended with status 1") {
			t.Errorf("a database that never works: %v", err)
		}
		if err := n.engine.StartTestDatabases(t.Context(), []model.Intent{database("four")}, nil); err == nil || !strings.Contains(err.Error(), "the secret password does not exist") {
			t.Errorf("a database without its secret: %v", err)
		}
	})
}
