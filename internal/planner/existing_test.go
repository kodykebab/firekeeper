package planner

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// existing describes a container of another tool, whose restart policy was "always" before the takeover.
func existing(desired model.DesiredState, state model.ObservedState, policy string) Input {
	instance := container("e", 2, state)
	instance.RestartPolicy = policy
	in := input(desired, instance)
	in.Intent.Container = &model.Container{Existing: &model.ExistingContainer{ID: "e", RestartPolicy: "always"}}
	return in
}

func TestExistingContainerTable(t *testing.T) {
	const running, stopped, removed = model.DesiredRunning, model.DesiredStopped, model.DesiredRemoved
	const up, down = model.ObservedRunning, model.ObservedStopped
	gone := func(in *Input) { in.Instances = nil }
	restart := func(in *Input) { in.Intent.Restart = 1 }
	check(t, []expectation{
		{"the runtime still restarts it", existing(running, up, "always"), ActionSetRestart, "e", ""},
		{"the runtime still restarts a stopped one", existing(stopped, down, "always"), ActionSetRestart, "e", ""},
		{"another policy than the manifest says", existing(running, up, "on-failure:3"), ActionBlock, "", model.ReasonContainerUnsafe},
		{"unsafe", with(existing(running, up, "always"), func(in *Input) { in.Instances[0].Problem = "no" }), ActionBlock, "", model.ReasonContainerUnsafe},
		{"runs", existing(running, up, "no"), ActionNone, "", ""},
		{"exited", existing(running, down, "no"), ActionStart, "e", ""},
		{"exited too often", with(existing(running, down, "no"), fiveStarts), ActionBlock, "", model.ReasonCrashLoop},
		{"paused by another tool", existing(running, model.ObservedPaused, "no"), ActionBlock, "", model.ReasonPaused},
		{"restart", with(existing(running, up, "no"), restart), ActionStop, "e", ""},
		{"restart, stopped", with(existing(running, down, "no"), restart), ActionStart, "e", ""},
		{"gone", with(existing(running, up, "no"), gone), ActionBlock, "", model.ReasonContainerMissing},
		{"stop", existing(stopped, up, "no"), ActionStop, "e", ""},
		{"stopped", existing(stopped, down, "no"), ActionNone, "", ""},
		{"give back", existing(removed, up, "no"), ActionSetRestart, "e", ""},
		{"give back a stopped one", existing(removed, down, "no"), ActionSetRestart, "e", ""},
		{"given back", existing(removed, up, "always"), ActionFinish, "", ""},
		{"give back, gone", with(existing(removed, up, "no"), gone), ActionFinish, "", ""},
		{"give back an unsafe one that nobody touched", with(existing(removed, up, "always"), func(in *Input) { in.Instances[0].Problem = "no" }), ActionFinish, "", ""},
		{"give back after a backup froze it", with(existing(removed, model.ObservedPaused, "no"), func(in *Input) { in.Record.FrozenID, in.Record.FrozenAt = "e", now.Add(-time.Second) }), ActionThaw, "e", ""},
	})
}
