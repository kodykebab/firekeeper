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
