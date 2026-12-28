package engine

import (
	"context"
	"math/rand/v2"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// checkStill checks that no container of the workload can write.
func (n *node) checkStill(name string) {
	n.t.Helper()
	for _, instance := range n.runtime.Of(name) {
		if instance.State == model.ObservedRunning {
			n.t.Errorf("%s runs during a backup or a restore: %+v", name, n.status(name))
		}
	}
	n.checkRules()
}

// TestFreezeForBackup covers workloads that run, sleep and are stopped, and a visitor and a crash meanwhile.
func TestFreezeForBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.runtime.Serve("web", func(connection net.Conn) { connection.Read(make([]byte, 1)) })
		n.want("web", keep)
		n.want("asleep", freezes)
		n.want("off", stopped)
		time.Sleep(11 * time.Minute)
		all := []string{"web", "asleep", "off"}
		release, err := n.engine.Freeze(t.Context(), all)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range all {
			n.checkStill(name)
		}
		if n.engine.Asleep("web") || !n.engine.Asleep("asleep") {
			t.Error("the idle view takes the backup for a sleep")
		}
		visited := make(chan error, 1)
		go func() {
			connection, err := n.engine.Dial(t.Context(), "web", 80)
			if err == nil {
				connection.Close()
			}
			visited <- err
		}()
		n.runtime.Crash("asleep")
		n.want("off", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(5 * time.Minute)
		for _, name := range all {
			n.checkStill(name)
		}
		if err := release(); err != nil {
			t.Error(err)
		}
		if err := <-visited; err != nil {
			t.Error("the visitor got no answer:", err)
		}
		time.Sleep(10 * time.Second)
		n.checkRunning("web")
		n.checkRunning("off")
		n.checkAsleep("asleep")
	})
}

// TestBackupEndsWithAgent covers an end of the agent while it freezes and while a container is frozen.
func TestBackupEndsWithAgent(t *testing.T) {
	for _, moment := range []string{"before", "after", "later"} {
		t.Run(moment, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := newNode(t)
				defer func() { n.stop() }()
				n.want("web", keep)
				time.Sleep(time.Second)
				n.runtime.SetHook(moment, func(call string) {
					if call == "freeze" {
						n.store.Close()
						n.cancel()
					}
				})
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				if _, err := n.engine.Freeze(ctx, []string{"web"}); (err == nil) != (moment == "later") {
					t.Fatal(err)
				}
				if moment == "later" {
					n.kill()
				}
				n.runtime.SetHook(moment, nil)
				n.start()
				time.Sleep(time.Minute)
				n.checkRunning("web")
			})
		})
	}
}

// TestBackupDuringHolds covers a host that stops and a maintenance hold.
func TestBackupDuringHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("web", keep)
		time.Sleep(time.Second)
		release, err := n.engine.Freeze(t.Context(), []string{"web"})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		n.engine.PrepareForStop(ctx)
		cancel()
		if err := release(); err == nil {
			t.Error("the copy counts, although the container ran again")
		}
		n.checkRunning("web")
		n.engine.Resume()

		if release, err = n.engine.Freeze(t.Context(), []string{"web"}); err != nil {
			t.Fatal(err)
		}
		if err := n.store.SetHold(t.Context(), model.ReasonMaintenance, "test"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		n.checkStill("web")
		if err := release(); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Second)
		n.checkRunning("web")

		ctx, cancel = context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := n.engine.Freeze(ctx, []string{"web"}); err == nil || !strings.Contains(err.Error(), "web") {
			t.Errorf("a freeze during the hold gave %v", err)
		}
		n.checkRunning("web")
	})
}

// TestStopForRestore covers the order of the stop, the saved intent and an agent that starts during a restore.
func TestStopForRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("db", keep)
		n.want("web", func(intent *model.Intent) {
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		})
		time.Sleep(5 * time.Second)
		both := []string{"db", "web"}
		if _, err := n.engine.Stop(t.Context(), both); err != nil {
			t.Fatal(err)
		}
		if calls := n.runtime.Calls(); !slices.Equal(calls[len(calls)-2:], []string{"stop", "stop"}) {
			t.Errorf("got %v", calls)
		}
		if status := n.status("web"); status.Reason != model.ReasonRestore || status.Converged {
			t.Errorf("got %+v", status)
		}
		n.kill()
		n.beforeStart = func(engine *Engine) { engine.KeepStopped(both) }
		n.start()
		time.Sleep(time.Minute)
		for _, name := range both {
			n.checkStill(name)
		}
		release, err := n.engine.Stop(t.Context(), both)
		if err != nil {
			t.Fatal(err)
		}
		if err := release(); err != nil {
			t.Error(err)
		}
		time.Sleep(10 * time.Second)
		for _, name := range both {
			n.checkRunning(name)
		}

		n.runtime.IgnoreStop["db"] = true
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		if _, err := n.engine.Stop(ctx, both); err == nil || !strings.HasSuffix(err.Error(), ": db") {
			t.Errorf("a container that ignores the stop request gave %v", err)
		}
		n.checkRules()
	})
}

// TestRestoreEndsCrashLoop covers an app that cannot start with its data until a restore.
func TestRestoreEndsCrashLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("db", keep)
		for range 6 {
			time.Sleep(20 * time.Second)
			n.runtime.Crash("db")
		}
		time.Sleep(20 * time.Second)
		if status := n.status("db"); status.Reason != model.ReasonCrashLoop {
			t.Fatalf("got %+v", status)
		}
		release, err := n.engine.Stop(t.Context(), []string{"db"})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if err := release(); err != nil {
			t.Error(err)
		}
		time.Sleep(5 * time.Second)
		n.checkRunning("db")
	})
}

// randomStill holds a workload for a backup or a restore in a random history.
func (n *node) randomStill(random *rand.Rand, name string) {
	hold := n.engine.Stop
	// A backup freezes only containers with a volume, and those never run next to an older one.
	if n.intents[name].Exclusive() {
		hold = n.engine.Freeze
	}
	length := time.Duration(random.IntN(40)) * time.Second
	n.stills.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if release, err := hold(ctx, []string{name}); err == nil {
			time.Sleep(length)
			release()
		}
	})
}

// waitForThaw waits until no backup is active and its containers run again.
func (n *node) waitForThaw() {
	n.t.Helper()
	n.stills.Wait()
	for range 600 {
		workloads, err := n.store.Workloads(context.Background())
		if err != nil {
			n.t.Fatal(err)
		}
		if !slices.ContainsFunc(workloads, func(workload store.Workload) bool { return workload.Record.FrozenForBackup }) {
			return
		}
		time.Sleep(time.Second)
	}
	workloads, _ := n.store.Workloads(context.Background())
	for _, workload := range workloads {
		n.t.Logf("%s: %+v, status %+v", workload.Intent.Name, workload.Record, n.status(workload.Intent.Name))
	}
	n.t.Fatal("a container stays frozen after the backup")
}
