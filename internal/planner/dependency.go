package planner

import (
	"fmt"
	"maps"
	"slices"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Peer is the current state of another workload in the same stack.
type Peer struct {
	Intent model.Intent
	// Running means that a fresh observation shows a running instance.
	Running bool
	// Stopped means that a fresh observation shows no running instance.
	Stopped bool
	// Current means that the running instance has the generation of the intent.
	Current bool
	Health  model.Health
	// Asleep means that the agent froze or stopped the workload. InUse means that a person needs it now.
	Asleep bool
	InUse  bool
	// RestDue means that the frozen workload should stop. It wakes for that, and can need its dependencies.
	RestDue bool
}

// Needed reports whether an awake workload of the stack needs this one. The dependencies have no cycle.
func Needed(name string, peers map[string]Peer) bool { return needed(name, peers, true) }

// Awaited is Needed without the workloads that wake only for their own stop.
func Awaited(name string, peers map[string]Peer) bool { return needed(name, peers, false) }

func needed(name string, peers map[string]Peer, rests bool) bool {
	for _, peer := range peers {
		_, needs := peer.Intent.DependsOn[name]
		if needs && peer.Intent.Desired == model.DesiredRunning && (!peer.Asleep || peer.InUse || rests && peer.RestDue && !DependentUp(peer.Intent.Name, peers) || needed(peer.Intent.Name, peers, rests)) {
			return true
		}
	}
	return false
}

// DependentUp reports whether a workload that needs this one runs or is frozen.
func DependentUp(name string, peers map[string]Peer) bool {
	for _, peer := range peers {
		if _, needs := peer.Intent.DependsOn[name]; needs && !peer.Stopped {
			return true
		}
	}
	return false
}

// DependencyAsleep reports whether a workload that this one needs is asleep.
func DependencyAsleep(intent model.Intent, peers map[string]Peer) bool {
	for name := range intent.DependsOn {
		if peers[name].Asleep {
			return true
		}
	}
	return false
}

// DependencyProblem returns why the dependencies of the workload are not met, or "".
func DependencyProblem(intent model.Intent, peers map[string]Peer) string {
	for _, name := range slices.Sorted(maps.Keys(intent.DependsOn)) {
		peer, found := peers[name]
		switch {
		case !found:
			return fmt.Sprintf("%s is not on this node", name)
		case !peer.Running || !peer.Current:
			return fmt.Sprintf("%s is not running", name)
		case intent.DependsOn[name] == model.ConditionHealthy && peer.Health != model.HealthHealthy:
			return fmt.Sprintf("%s is not healthy", name)
		}
	}
	return ""
}

// DependentsRunning reports whether a workload that needs this one must stop first.
// It ignores workloads that should keep running, because they do not stop with this one.
func DependentsRunning(name string, peers map[string]Peer) bool {
	for _, peer := range peers {
		_, needs := peer.Intent.DependsOn[name]
		if needs && peer.Intent.Desired != model.DesiredRunning && !peer.Stopped {
			return true
		}
	}
	return false
}
