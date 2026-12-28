package engine

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
)

func hourly(intent *model.Intent) {
	intent.Task = &model.Task{Schedule: "@hourly", Timeout: model.Duration(30 * time.Minute)}
}

// nextHour sleeps until just after the next time of the schedule.
func (n *node) nextHour() {
	n.t.Helper()
	next := n.intents["report"].Task.Next(time.Now())
	time.Sleep(time.Until(next) + time.Second)
}

func (n *node) starts() (count int) {
	for _, call := range n.runtime.Calls() {
		if call == "start" {
			count++
		}
	}
	return count
}

func (n *node) checkLastRun(problem string) {
	n.t.Helper()
	status := n.status("report")
	if last := status.Task.Last; last.WantedAt.IsZero() || last.Problem != problem || !status.Converged || status.State == model.ObservedCrashed {
		n.t.Fatalf("want the problem %q in %+v, %+v", problem, status, *status.Task)
	}
	n.checkRules()
}

func TestTaskRunsAtItsTimes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("db", freezes)
		n.want("report", func(intent *model.Intent) {
			hourly(intent)
			intent.DependsOn = map[string]model.Condition{"db": model.ConditionStarted}
		})
		time.Sleep(20 * time.Minute)
		if status := n.status("report"); !status.Converged || status.Task.NextAt.IsZero() || slices.Contains(n.runtime.Calls()[3:], "create") {
			t.Fatalf("before the first run: %+v, %q", status, n.runtime.Calls())
		}
		n.checkAsleep("db")
		n.nextHour()
		n.checkRunning("report")
		n.checkRunning("db")
		time.Sleep(15 * time.Minute)
		n.checkRunning("db") // the task needs it for longer than its idle time
		first := n.runtime.Of("report")[0].RuntimeID
		n.runtime.End("report", 0)
		time.Sleep(time.Second)
		n.checkLastRun("")
		if last := n.status("report").Task.Last; last.FinishedAt.Sub(last.StartedAt).Round(time.Minute) != 15*time.Minute {
			t.Errorf("the times of the run: %+v", last)
		}
		time.Sleep(15 * time.Minute)
		n.checkAsleep("db")
		if containers := n.runtime.Of("report"); len(containers) != 1 || containers[0].RuntimeID != first {
			t.Errorf("the logs of the last run are gone: %+v", containers)
		}
		n.nextHour()
		n.checkRunning("report")
		if second := n.runtime.Of("report")[0].RuntimeID; second == first {
			t.Error("the second run got the old container")
		}
	})
}

func TestTaskFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("report", hourly)
		n.nextHour()
		n.runtime.End("report", 3)
		time.Sleep(10 * time.Minute)
		n.checkLastRun("it ended with status 3")
		if n.starts() != 1 {
			t.Errorf("a failed run started again: %q", n.runtime.Calls())
		}
		n.nextHour()
		time.Sleep(31 * time.Minute)
		n.checkLastRun("it ran longer than 30m0s")
		n.nextHour()
		n.runtime.Crash("report")
		time.Sleep(time.Second)
		n.runtime.Vanish("report")
		n.checkLastRun("it ended with status 1")
		problem := "not mounted"
		n.volume.Store(&problem)
		n.want("report", func(intent *model.Intent) { intent.Volumes = []model.Volume{{Name: "data"}} })
		n.nextHour()
		if status := n.status("report"); status.Reason != model.ReasonVolumeNotReady || status.Converged {
			t.Errorf("without its volume: %+v", status)
		}
		n.want("report", func(intent *model.Intent) { intent.Task.Schedule = "" })
		time.Sleep(planner.TaskLateness + sweepInterval)
		n.checkLastRun("it could not start for 1h0m0s")
	})
}

func TestTaskOnRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer n.stop()
		n.want("report", func(intent *model.Intent) {
			hourly(intent)
			intent.Task.Schedule = ""
			intent.Restart = 4 // from another node
		})
		time.Sleep(3 * time.Hour)
		if n.starts() != 0 || !n.status("report").Task.NextAt.IsZero() {
			t.Fatalf("a task without a schedule ran: %q", n.runtime.Calls())
		}
		request := func(intent *model.Intent) { intent.Restart++ }
		n.want("report", request)
		time.Sleep(time.Second)
		n.checkRunning("report")
		n.want("report", request)
		time.Sleep(time.Second)
		n.runtime.End("report", 0)
		time.Sleep(time.Minute)
		n.checkLastRun("")
		if n.starts() != 1 {
			t.Errorf("a request during a run started another one: %q", n.runtime.Calls())
		}
		n.want("report", request)
		time.Sleep(time.Second)
		n.want("report", stopped)
		time.Sleep(time.Second)
		if status := n.status("report"); status.State != model.ObservedStopped || status.Task.Last.Problem != "somebody stopped it" {
			t.Errorf("a stopped task: %+v, %+v", status, *status.Task)
		}
		n.want("report", func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(time.Minute)
		if n.starts() != 2 {
			t.Errorf("the end of a stop is no request for a run: %q", n.runtime.Calls())
		}
	})
}

func TestTaskWhileTheAgentIsOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.want("report", hourly)
		n.nextHour()
		n.kill()
		time.Sleep(time.Minute)
		n.runtime.End("report", 2)
		n.start()
		time.Sleep(time.Second)
		n.checkLastRun("it ended with status 2")

		n.kill()
		n.nextHour()
		time.Sleep(20 * time.Minute)
		n.start()
		time.Sleep(time.Second)
		n.checkRunning("report") // late, but not too late
		n.runtime.End("report", 0)
		time.Sleep(time.Second)
		if n.starts() != 2 || !n.status("report").Task.MissedAt.IsZero() {
			t.Errorf("%d starts, %+v", n.starts(), *n.status("report").Task)
		}
		n.want("report", func(intent *model.Intent) { intent.Task.Schedule = "0 */6 * * *" })
		next := n.intents["report"].Task.Next(time.Now())
		n.kill()
		time.Sleep(time.Until(next) + planner.TaskLateness + time.Minute)
		n.start()
		time.Sleep(time.Second)
		if missed := n.status("report").Task.MissedAt; n.starts() != 2 || !missed.Equal(next) {
			t.Errorf("%d starts, and %s was missed instead of %s", n.starts(), missed, next)
		}
	})
}

// TestTaskRunsOncePerTime kills the agent at each step of a run.
func TestTaskRunsOncePerTime(t *testing.T) {
	for delay := range 30 {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t)
			defer func() { n.stop() }()
			n.want("report", hourly)
			n.nextHour()
			n.runtime.End("report", 0)
			time.Sleep(time.Until(n.intents["report"].Task.Next(time.Now())) + time.Duration(delay)*time.Millisecond)
			n.kill()
			n.start()
			time.Sleep(time.Second)
			n.runtime.End("report", 0)
			time.Sleep(10 * time.Minute)
			n.checkLastRun("")
			if n.starts() != 2 {
				t.Errorf("killed after %d ms: %d starts for two times", delay, n.starts())
			}
		})
	}
}
