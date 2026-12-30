package planner

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func container(id string, generation uint64, state model.ObservedState) model.Instance {
	return model.Instance{RuntimeID: id, Generation: generation, State: state, StartedAt: now.Add(-time.Minute)}
}

// input describes a container at generation 2 with nothing in its way.
func input(desired model.DesiredState, instances ...model.Instance) Input {
	return Input{
		Now: now, Fresh: true, ImageReady: true, Instances: instances,
		Intent: model.Intent{
			WorkloadID: "w1", Stack: "notes", Name: "web", Generation: 2, Desired: desired,
			StopTimeout: model.Duration(30 * time.Second), Container: &model.Container{Image: "web:1", MemoryBytes: 1 << 20},
		},
	}
}

func domain(state model.ObservedState) model.Instance {
	return model.Instance{RuntimeID: "vm", State: state, Reason: "io-error"}
}

func vmInput(desired model.DesiredState, instances ...model.Instance) Input {
	in := input(desired, instances...)
	in.Intent.Container, in.Intent.VM = nil, &model.VM{DomainUUID: "vm"}
	return in
}

func with(in Input, changes ...func(*Input)) Input {
	for _, change := range changes {
		change(&in)
	}
	return in
}

func fiveStarts(in *Input) {
	for minute := range 5 {
		in.Record.Starts = append(in.Record.Starts, now.Add(-time.Duration(minute)*time.Minute))
	}
}

func started(age time.Duration) func(*Input) {
	return func(in *Input) { in.Record.Starts = []time.Time{now.Add(-age)} }
}

func stopSent(age time.Duration) func(*Input) {
	return func(in *Input) {
		in.Instances[0].StartedAt = now.Add(-time.Hour)
		in.Record.StopSentTo, in.Record.StopSentAt = in.Instances[0].RuntimeID, now.Add(-age)
	}
}

func stopRepeated(age time.Duration) func(*Input) {
	return func(in *Input) { in.Record.StopRepeatedAt = now.Add(-age) }
}

type expectation struct {
	name   string
	in     Input
	action Action
	target string
	reason model.Reason
}

func check(t *testing.T, cases []expectation) {
	t.Helper()
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := Decide(test.in)
			if got.Action != test.action || got.Target != test.target || got.Reason != test.reason {
				t.Errorf("got %s %q %s (%s), want %s %q %s", got.Action, got.Target, got.Reason, got.Detail, test.action, test.target, test.reason)
			}
		})
	}
}

// idleFor makes the container freeze after ten minutes without use.
func idleFor(unused time.Duration) func(*Input) {
	return func(in *Input) {
		in.Intent.FreezeAfter, in.LastUse = model.Duration(10*time.Minute), now.Add(-unused)
		in.Instances[0].StartedAt = now.Add(-time.Hour)
	}
}

func frozen(in *Input) { in.Record.FrozenID = in.Instances[0].RuntimeID }

func inUse(in *Input) { in.InUse = true }

// frozenFor makes the frozen container stop after one hour in the freezer.
func frozenFor(age time.Duration) func(*Input) {
	return func(in *Input) {
		frozen(in)
		in.Intent.FreezeAfter, in.Intent.StopAfter = model.Duration(10*time.Minute), model.Duration(time.Hour)
		in.Record.FrozenAt = now.Add(-age)
	}
}

func resting(in *Input) { in.Record.RestingID = in.Instances[0].RuntimeID }

func TestRestTable(t *testing.T) {
	const running, stopped, removed = model.DesiredRunning, model.DesiredStopped, model.DesiredRemoved
	awake, paused, ended := container("c2", 2, model.ObservedRunning), container("c2", 2, model.ObservedPaused), container("c2", 2, model.ObservedStopped)
	check(t, []expectation{
		{"frozen for a short time", with(input(running, paused), frozenFor(59*time.Minute)), ActionNone, "", ""},
		{"frozen for long", with(input(running, paused), frozenFor(time.Hour)), ActionThaw, "c2", ""},
		{"frozen for long, needed by a frozen one", with(input(running, paused), frozenFor(time.Hour), func(in *Input) { in.DependentUp = true }), ActionNone, "", ""},
		{"frozen for long, dependency asleep", with(input(running, paused), frozenFor(time.Hour), func(in *Input) { in.DependencyAsleep = true }), ActionWait, "", model.ReasonDependency},
		{"frozen for long during a hold", with(input(running, paused), frozenFor(time.Hour), func(in *Input) { in.Hold = model.ReasonMaintenance }), ActionWait, "", model.ReasonMaintenance},
		{"awake for the stop", with(input(running, awake), resting), ActionStop, "c2", ""},
		{"awake for the stop, then needed", with(input(running, awake), resting, inUse), ActionNone, "", ""},
		{"stop sent, then needed", with(input(running, awake), resting, stopSent(time.Second), inUse), ActionWait, "", model.ReasonStopping},
		{"ignores the stop", with(input(running, awake), resting, stopSent(time.Minute)), ActionBlock, "", model.ReasonStopTimeout},
		{"at rest", with(input(running, ended), resting), ActionNone, "", ""},
		{"at rest and needed", with(input(running, ended), resting, inUse), ActionStart, "c2", ""},
		{"at rest and needed, dependency stopped", with(input(running, ended), resting, inUse, func(in *Input) { in.DependencyProblem = "db is not running" }), ActionWait, "", model.ReasonDependency},
		{"ended by itself", input(running, ended), ActionStart, "c2", ""},
		{"stop while at rest", with(input(stopped, ended), resting), ActionNone, "", ""},
		{"remove while at rest", with(input(removed, ended), resting), ActionDelete, "c2", ""},
		{"older one at rest", with(input(running, container("c1", 1, model.ObservedStopped)), resting), ActionCreate, "", ""},
	})
}

func TestFreezeTable(t *testing.T) {
	const running, stopped, removed = model.DesiredRunning, model.DesiredStopped, model.DesiredRemoved
	awake, paused := container("c2", 2, model.ObservedRunning), container("c2", 2, model.ObservedPaused)
	old := container("c1", 1, model.ObservedPaused)
	check(t, []expectation{
		{"idle", with(input(running, awake), idleFor(10*time.Minute)), ActionFreeze, "c2", ""},
		{"not idle yet", with(input(running, awake), idleFor(9*time.Minute)), ActionNone, "", ""},
		{"in use", with(input(running, awake), idleFor(time.Hour), inUse), ActionNone, "", ""},
		{"started a moment ago", with(input(running, awake), idleFor(time.Hour), func(in *Input) { in.Instances[0].StartedAt = now }), ActionNone, "", ""},
		{"never healthy", with(input(running, awake), idleFor(time.Hour), func(in *Input) { in.Intent.Health = &model.HealthCheck{} }), ActionNone, "", ""},
		{"idle during a hold", with(input(running, awake), idleFor(time.Hour), func(in *Input) { in.Hold = model.ReasonMaintenance }), ActionWait, "", model.ReasonMaintenance},
		{"asleep", with(input(running, paused), idleFor(time.Hour), frozen), ActionNone, "", ""},
		{"asleep and needed", with(input(running, paused), idleFor(time.Hour), frozen, inUse), ActionThaw, "c2", ""},
		{"asleep and needed, dependency asleep", with(input(running, paused), idleFor(time.Hour), frozen, inUse, func(in *Input) { in.DependencyAsleep = true }), ActionWait, "", model.ReasonDependency},
		{"paused by another tool", with(input(running, paused), idleFor(time.Hour), inUse), ActionBlock, "", model.ReasonPaused},
		{"asleep while the host stops", with(input(running, paused), frozen, func(in *Input) { in.Hold = model.ReasonHostStopping }), ActionThaw, "c2", ""},
		{"paused by another tool while the host stops", with(input(running, paused), func(in *Input) { in.Hold = model.ReasonHostStopping }), ActionWait, "", model.ReasonHostStopping},
		{"asleep while the host sleeps", with(input(running, paused), frozen, func(in *Input) { in.Hold = model.ReasonHostSleeping }), ActionNone, "", ""},
		{"end of a backup after many failures", with(input(running, paused), frozen, func(in *Input) {
			in.Record.FrozenForBackup, in.Record.Attempts = true, MaximumAttempts
		}), ActionThaw, "c2", ""},
		{"end of a backup after many failures, new version", with(input(running, old), backedUp, withVolume, func(in *Input) { in.Record.Attempts = MaximumAttempts }), ActionThaw, "c1", ""},
		{"end of a backup, new image not pulled", with(input(running, old), backedUp, withVolume, func(in *Input) { in.ImageReady = false }), ActionThaw, "c1", ""},
		{"end of a backup, volume missing", with(input(running, old), backedUp, withVolume, func(in *Input) { in.VolumeProblem = "gone" }), ActionThaw, "c1", ""},
		{"forced stop at the end of a backup", with(input(stopped, paused), backedUp, func(in *Input) { in.Intent.ForceStop = true }), ActionKill, "c2", ""},
		{"stop while asleep", with(input(stopped, paused), frozen), ActionThaw, "c2", ""},
		{"remove while asleep", with(input(removed, paused), frozen), ActionThaw, "c2", ""},
		{"older one asleep", with(input(running, container("c1", 1, model.ObservedPaused)), frozen), ActionThaw, "c1", ""},
		{"older one asleep, image not pulled", with(input(running, container("c1", 1, model.ObservedPaused)), frozen, func(in *Input) { in.ImageReady = false }), ActionPull, "", ""},
	})
}

func backedUp(in *Input) {
	frozen(in)
	in.Record.FrozenForBackup = true
}

func withVolume(in *Input) { in.Intent.Volumes = []model.Volume{{Name: "data"}} }

func withHealth(health model.Health) func(*Input) {
	return func(in *Input) { in.Intent.Health, in.Health = &model.HealthCheck{}, health }
}

func rejected(in *Input) { in.Record.Rejection = &Rejection{KeptID: "c1", Detail: "it failed"} }

func ranFor(age time.Duration) func(*Input) {
	return func(in *Input) { in.Instances[1].StartedAt = now.Add(-age) }
}

func TestSwitchTable(t *testing.T) {
	const running = model.DesiredRunning
	old, next := container("c1", 1, model.ObservedRunning), container("c2", 2, model.ObservedRunning)
	ended, idle := container("c2", 2, model.ObservedStopped), container("c1", 1, model.ObservedStopped)
	check(t, []expectation{
		{"new one created", input(running, old, container("c2", 2, model.ObservedCreated)), ActionStart, "c2", ""},
		{"no check, a moment", with(input(running, old, next), ranFor(time.Second)), ActionWait, "", model.ReasonSwitching},
		{"no check, long enough", with(input(running, old, next), ranFor(SwitchUptime)), ActionStop, "c1", ""},
		{"not healthy yet", with(input(running, old, next), withHealth("")), ActionWait, "", model.ReasonSwitching},
		{"healthy", with(input(running, old, next), withHealth(model.HealthHealthy)), ActionStop, "c1", ""},
		{"never healthy", with(input(running, old, next), withHealth(model.HealthUnhealthy), ranFor(SwitchTimeout)), ActionReject, "c1", ""},
		{"new one ended", input(running, old, ended), ActionReject, "c1", ""},
		{"new one ended after the switch", with(input(running, old, ended), stopSent(time.Second)), ActionWait, "", model.ReasonStopping},
		{"new one with a volume", with(input(running, old, next), withVolume), ActionStop, "c1", ""},
		{"rejected, still runs", with(input(running, old, next), rejected), ActionStop, "c2", ""},
		{"rejected", with(input(running, old, ended), rejected), ActionBlock, "", model.ReasonVersionFailed},
		{"rejected, after a boot", with(input(running, idle, ended), rejected), ActionStart, "c1", ""},
		{"rejected, the old one is gone", with(input(running, ended), rejected), ActionStart, "c2", ""},
		{"only the route changed", with(input(running, next, old), func(in *Input) { in.Intent.Generation, in.Intent.ContainerGeneration = 3, 2 }), ActionStop, "c1", ""},
		{"a third version arrives", with(input(running, next, old), func(in *Input) { in.Intent.Generation = 3 }), ActionStop, "c2", ""},
	})
}

func TestContainerTable(t *testing.T) {
	const running, stopped, removed = model.DesiredRunning, model.DesiredStopped, model.DesiredRemoved
	check(t, []expectation{
		{"running, current", input(running, container("c2", 2, model.ObservedRunning)), ActionNone, "", ""},
		{"missing", input(running), ActionCreate, "", ""},
		{"missing, image not pulled", with(input(running), func(in *Input) { in.ImageReady = false }), ActionPull, "", ""},
		{"created", input(running, container("c2", 2, model.ObservedCreated)), ActionStart, "c2", ""},
		{"exited", input(running, container("c2", 2, model.ObservedCrashed)), ActionStart, "c2", ""},
		{"exited, at the crash limit", with(input(running, container("c2", 2, model.ObservedCrashed)), fiveStarts), ActionBlock, "", model.ReasonCrashLoop},
		{"older runs, image not pulled", with(input(running, container("c1", 1, model.ObservedRunning)), func(in *Input) { in.ImageReady = false }), ActionPull, "", ""},
		{"older runs", input(running, container("c1", 1, model.ObservedRunning)), ActionCreate, "", ""},
		{"older runs with a volume", with(input(running, container("c1", 1, model.ObservedRunning)), withVolume), ActionStop, "c1", ""},
		{"older runs, volume missing", with(input(running, container("c1", 1, model.ObservedRunning)), func(in *Input) { in.VolumeProblem = "gone" }), ActionWait, "", model.ReasonVolumeNotReady},
		{"older exited", input(running, container("c1", 1, model.ObservedStopped)), ActionCreate, "", ""},
		{"older exited, new runs", input(running, container("c1", 1, model.ObservedStopped), container("c2", 2, model.ObservedRunning)), ActionDelete, "c1", ""},
		{"older paused", input(running, container("c1", 1, model.ObservedPaused)), ActionBlock, "", model.ReasonPaused},
		{"paused", input(running, container("c2", 2, model.ObservedPaused)), ActionBlock, "", model.ReasonPaused},
		{"stopping", input(running, container("c2", 2, model.ObservedStopping)), ActionWait, "", model.ReasonStopping},
		{"stopping for too long", with(input(running, container("c2", 2, model.ObservedStopping)), func(in *Input) { in.StoppingSince = now.Add(-31 * time.Second) }), ActionBlock, "", model.ReasonStopTimeout},
		{"stop a running one", input(stopped, container("c1", 1, model.ObservedRunning)), ActionStop, "c1", ""},
		{"stop was sent", with(input(stopped, container("c1", 1, model.ObservedRunning)), stopSent(29*time.Second)), ActionWait, "", model.ReasonStopping},
		{"stop timed out", with(input(stopped, container("c1", 1, model.ObservedRunning)), stopSent(30*time.Second)), ActionBlock, "", model.ReasonStopTimeout},
		{"stop, exited", input(stopped, container("c1", 1, model.ObservedStopped)), ActionNone, "", ""},
		{"stop, missing", input(stopped), ActionNone, "", ""},
		{"stop, paused", input(stopped, container("c1", 1, model.ObservedPaused)), ActionBlock, "", model.ReasonPaused},
		{"remove a running one", input(removed, container("c1", 1, model.ObservedRunning)), ActionStop, "c1", ""},
		{"remove, exited", input(removed, container("c1", 1, model.ObservedStopped)), ActionDelete, "c1", ""},
		{"remove, gone", input(removed), ActionFinish, "", ""},
		{"not fresh", with(input(running), func(in *Input) { in.Fresh = false }), ActionObserve, "", model.ReasonNotObserved},
		{"duplicate", input(running, container("a", 2, model.ObservedRunning), container("b", 2, model.ObservedStopped)), ActionBlock, "", model.ReasonDuplicate},
		{"newer generation", input(running, container("c3", 3, model.ObservedRunning)), ActionBlock, "", model.ReasonNewerGeneration},
	})
}

func TestVMTable(t *testing.T) {
	const running, stopped, removed = model.DesiredRunning, model.DesiredStopped, model.DesiredRemoved
	unresolved := func(action Action) func(*Input) {
		return func(in *Input) { in.Record.Operation = &Operation{ID: "op1", Action: action, Target: "vm"} }
	}
	check(t, []expectation{
		{"running", vmInput(running, domain(model.ObservedRunning)), ActionNone, "", ""},
		{"shut off", vmInput(running, domain(model.ObservedStopped)), ActionStart, "vm", ""},
		{"shut off, at the crash limit", with(vmInput(running, domain(model.ObservedStopped)), fiveStarts), ActionBlock, "", model.ReasonCrashLoop},
		{"crashed", vmInput(running, domain(model.ObservedCrashed)), ActionObserve, "", model.ReasonDomainCrashed},
		{"paused", vmInput(running, domain(model.ObservedPaused)), ActionBlock, "", model.ReasonPaused},
		{"other", vmInput(running, domain(model.ObservedOther)), ActionBlock, "", model.ReasonUnexpectedState},
		{"shutting down", vmInput(running, domain(model.ObservedStopping)), ActionWait, "", model.ReasonStopping},
		{"stop a running one", vmInput(stopped, domain(model.ObservedRunning)), ActionStop, "vm", ""},
		{"stop was sent", with(vmInput(stopped, domain(model.ObservedRunning)), stopSent(time.Second)), ActionWait, "", model.ReasonStopping},
		{"stop was sent long ago", with(vmInput(stopped, domain(model.ObservedRunning)), stopSent(10*time.Second)), ActionStop, "vm", ""},
		{"stop was repeated", with(vmInput(stopped, domain(model.ObservedRunning)), stopSent(29*time.Second), stopRepeated(9*time.Second)), ActionWait, "", model.ReasonStopping},
		{"stop was repeated until the deadline", with(vmInput(stopped, domain(model.ObservedRunning)), stopSent(30*time.Second), stopRepeated(10*time.Second)), ActionBlock, "", model.ReasonStopTimeout},
		{"stop was sent, shutting down", with(vmInput(stopped, domain(model.ObservedStopping)), stopSent(20*time.Second)), ActionWait, "", model.ReasonStopping},
		{"stop, shut off", vmInput(stopped, domain(model.ObservedStopped)), ActionNone, "", ""},
		{"stop, paused", vmInput(stopped, domain(model.ObservedPaused)), ActionBlock, "", model.ReasonPaused},
		{"stop, crashed", vmInput(stopped, domain(model.ObservedCrashed)), ActionBlock, "", model.ReasonDomainCrashed},
		{"missing", vmInput(running), ActionBlock, "", model.ReasonDomainMissing},
		{"stop, missing", vmInput(stopped, domain(model.ObservedMissing)), ActionBlock, "", model.ReasonDomainMissing},
		{"remove", vmInput(removed, domain(model.ObservedRunning)), ActionFinish, "", ""},
		{"not fresh", with(vmInput(running), func(in *Input) { in.Fresh = false }), ActionObserve, "", model.ReasonNotObserved},
		{"unsafe domain", with(vmInput(running, domain(model.ObservedStopped)), func(in *Input) { in.DomainProblem = "autostart is on" }), ActionBlock, "", model.ReasonDomainUnsafe},
		{"unknown start", with(vmInput(running, domain(model.ObservedStopped)), unresolved(ActionStart)), ActionBlock, "", model.ReasonOperationUnknown},
		{"unknown start that can still work", with(vmInput(running, domain(model.ObservedPaused)), unresolved(ActionStart), started(29*time.Second)), ActionWait, "", model.ReasonOperationUnknown},
		{"unknown start, too long", with(vmInput(running, domain(model.ObservedStopped)), unresolved(ActionStart), started(30*time.Second)), ActionBlock, "", model.ReasonOperationUnknown},
		{"unknown start that worked", with(vmInput(running, domain(model.ObservedRunning)), unresolved(ActionStart)), ActionClearOperation, "", ""},
		{"unknown stop", with(vmInput(stopped, domain(model.ObservedRunning)), unresolved(ActionStop)), ActionBlock, "", model.ReasonOperationUnknown},
		{"unknown stop that can still work", with(vmInput(stopped, domain(model.ObservedRunning)), stopSent(20*time.Second), unresolved(ActionStop)), ActionWait, "", model.ReasonStopping},
		{"resolved by the user", with(with(vmInput(stopped, domain(model.ObservedRunning)), unresolved(ActionStop)), func(in *Input) { in.Intent.ResolveOperation = "op1" }), ActionClearOperation, "", ""},
		{"restart", with(vmInput(running, domain(model.ObservedRunning)), func(in *Input) { in.Intent.Restart = 1 }), ActionStop, "vm", ""},
		{"restart done", with(vmInput(running, domain(model.ObservedRunning)), func(in *Input) { in.Intent.Restart, in.Record.CompletedRestart = 1, 1 }), ActionNone, "", ""},
	})
}

func TestHoldStopsEveryAction(t *testing.T) {
	for _, hold := range []model.Reason{model.ReasonMaintenance, model.ReasonRecoveryHold} {
		in := with(input(model.DesiredRunning), func(in *Input) { in.Hold = hold })
		if got := Decide(in); got.Action != ActionWait || got.Reason != hold {
			t.Errorf("%s: got %+v", hold, got)
		}
		in.Instances = []model.Instance{container("c2", 2, model.ObservedRunning)}
		if got := Decide(in); got.Action != ActionNone || !got.Converged {
			t.Errorf("%s hides a running workload: %+v", hold, got)
		}
	}
}

func TestUnhealthy(t *testing.T) {
	unhealthy := func(restart, wasHealthy bool) Input {
		in := input(model.DesiredRunning, container("c2", 2, model.ObservedRunning))
		in.Health, in.Intent.RestartOnUnhealthy = model.HealthUnhealthy, restart
		if wasHealthy {
			in.Record.HealthyID, in.Record.HealthyStart = "c2", in.Instances[0].StartedAt
		}
		return in
	}
	earlierRun := unhealthy(true, true)
	earlierRun.Record.HealthyStart = now.Add(-time.Hour)
	check(t, []expectation{
		{"opted in", unhealthy(true, true), ActionStop, "c2", ""},
		{"not opted in", unhealthy(false, true), ActionNone, "", ""},
		{"never healthy", unhealthy(true, false), ActionNone, "", ""},
		{"healthy only in an earlier run", earlierRun, ActionNone, "", ""},
		{"at the crash limit", with(unhealthy(true, true), fiveStarts), ActionBlock, "", model.ReasonCrashLoop},
		{"ignores the signal", with(unhealthy(true, true), func(in *Input) {
			in.Record.StopSentTo, in.Record.StopSentAt = "c2", now.Add(-30*time.Second)
		}), ActionBlock, "", model.ReasonStopTimeout},
	})
}

func TestForceStopNeedsTheFlag(t *testing.T) {
	in := with(input(model.DesiredStopped, container("c1", 1, model.ObservedRunning)), stopSent(time.Hour))
	if got := Decide(in); got.Action != ActionBlock {
		t.Fatalf("a timeout led to %s", got.Action)
	}
	in.Intent.ForceStop = true
	if got := Decide(in); got.Action != ActionKill {
		t.Fatalf("got %s, want a kill", got.Action)
	}
}

func TestRetryLimit(t *testing.T) {
	record := Record{}
	at := now
	for attempt := range MaximumAttempts {
		in := with(input(model.DesiredRunning), func(in *Input) { in.Now, in.Record = at, record })
		decision := Decide(in)
		if decision.Action != ActionCreate {
			t.Fatalf("attempt %d: got %s %s", attempt+1, decision.Action, decision.Reason)
		}
		record = record.Begin("op", decision, at).Fail("no space", true, at)
		if delay := record.NextAttempt.Sub(at); delay <= 0 || delay > MaximumDelay {
			t.Fatalf("attempt %d: delay %s", attempt+1, delay)
		}
		early := with(in, func(in *Input) { in.Record = record })
		if got := Decide(early); attempt < MaximumAttempts-1 && got.Reason != model.ReasonRetryLater {
			t.Fatalf("attempt %d: retried without a delay: %s", attempt+1, got.Action)
		}
		at = record.NextAttempt
	}
	blocked := with(input(model.DesiredRunning), func(in *Input) { in.Now, in.Record = at, record })
	if got := Decide(blocked); got.Reason != model.ReasonActionFailed || got.Detail != "no space" {
		t.Fatalf("got %+v", got)
	}
	if again := record.ForNewGeneration(); again.Attempts != 0 {
		t.Fatal("a new generation kept the old attempts")
	}
}

// TestOutageHasNoLastAttempt checks that a long outage ends without a person, and that it leaves all attempts for later.
func TestOutageHasNoLastAttempt(t *testing.T) {
	record, at := Record{}, now
	missing := func(in *Input) { in.Now, in.Record, in.ImageReady = at, record, false }
	for outage := range 100 {
		if decision := Decide(with(input(model.DesiredRunning), missing)); decision.Action != ActionPull {
			t.Fatalf("outage %d: %+v", outage+1, decision)
		}
		record = record.FailDownload("429", at)
		if delay := record.NextAttempt.Sub(at); delay <= 0 || delay > maximumDownloadDelay {
			t.Fatalf("outage %d: delay %s", outage+1, delay)
		}
		want := model.ReasonRetryLater
		if outage+1 >= MaximumAttempts {
			want = model.ReasonImageUnavailable
		}
		if got := Decide(with(input(model.DesiredRunning), missing)); got.Action != ActionWait || got.Reason != want || got.Detail != "429" {
			t.Fatalf("outage %d: %+v", outage+1, got)
		}
		at = record.NextAttempt
	}
	if got := Decide(with(input(model.DesiredRunning), func(in *Input) { in.Now, in.Record = at, record })); got.Action != ActionCreate {
		t.Errorf("after the outage: %+v", got)
	}
	for range MaximumAttempts {
		record = record.Fail("unauthorized", false, at)
	}
	if got := Decide(with(input(model.DesiredRunning), missing)); got.Reason != model.ReasonActionFailed {
		t.Errorf("after a refusal: %+v", got)
	}
}

// TestFailedStartIsNoCrash checks that the user sees the error of the runtime.
func TestFailedStartIsNoCrash(t *testing.T) {
	record, at := Record{}, now
	in := input(model.DesiredRunning, container("c1", 2, model.ObservedCreated))
	for range MaximumAttempts {
		in.Now, in.Record = at, record
		decision := Decide(in)
		if decision.Action != ActionStart {
			t.Fatalf("got %+v", decision)
		}
		record = record.Begin("op", decision, at).Fail("the port is in use", true, at)
		at = record.NextAttempt
	}
	in.Now, in.Record = at, record
	if got := Decide(in); got.Reason != model.ReasonActionFailed || got.Detail != "the port is in use" {
		t.Errorf("got %+v", got)
	}
}

func TestStopSignalPerRun(t *testing.T) {
	in := with(input(model.DesiredStopped, container("c1", 1, model.ObservedRunning)), stopSent(time.Minute))
	in.Instances[0].StartedAt = now.Add(-time.Second)
	if got := Decide(in); got.Action != ActionStop {
		t.Fatalf("a container that was started again got %s", got.Action)
	}
}

func TestDependencies(t *testing.T) {
	web := model.Intent{Name: "web", Desired: model.DesiredRunning, DependsOn: map[string]model.Condition{"db": model.ConditionHealthy}}
	database := Peer{Running: true, Current: true, Health: model.HealthUnknown}
	if DependencyProblem(web, map[string]Peer{"db": database}) == "" {
		t.Error("a dependency without a health result counted as healthy")
	}
	database.Health = model.HealthHealthy
	if problem := DependencyProblem(web, map[string]Peer{"db": database}); problem != "" {
		t.Error(problem)
	}
	if DependencyProblem(web, nil) == "" {
		t.Error("a missing dependency was accepted")
	}
	if DependentsRunning("db", map[string]Peer{"web": {Intent: web, Running: true}}) {
		t.Error("the stop waits for a workload that should keep running")
	}
	web.Desired = model.DesiredStopped
	if !DependentsRunning("db", map[string]Peer{"web": {Intent: web, Running: true}}) {
		t.Error("the stop does not wait for its dependent")
	}
}
