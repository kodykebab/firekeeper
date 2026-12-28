package manifest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

func (w workload) setDependencies(intent *model.Intent, d document) error {
	for _, name := range slices.Sorted(maps.Keys(w.DependsOn)) {
		target, found := d.Workloads[name]
		if !found {
			return fmt.Errorf("depends_on: %q is not in this stack", name)
		}
		if target.Task != nil {
			return fmt.Errorf("depends_on: %s is a task, so it does not run all the time", name)
		}
		condition := model.Condition(w.DependsOn[name])
		switch condition {
		case model.ConditionStarted:
		case model.ConditionHealthy:
			if target.Health == nil {
				return fmt.Errorf("depends_on: %s has no health check", name)
			}
		default:
			return errors.New("depends_on: the condition must be started or healthy")
		}
		if intent.DependsOn == nil {
			intent.DependsOn = map[string]model.Condition{}
		}
		intent.DependsOn[name] = condition
	}
	return nil
}

func (d document) checkCycles() error {
	const visiting, done = 1, 2
	state := map[string]int{}
	var visit func(name string, trail []string) error
	visit = func(name string, trail []string) error {
		trail = append(trail, name)
		switch state[name] {
		case visiting:
			return fmt.Errorf("depends_on has a cycle: %s", strings.Join(trail, " -> "))
		case done:
			return nil
		}
		state[name] = visiting
		for _, next := range slices.Sorted(maps.Keys(d.Workloads[name].DependsOn)) {
			if err := visit(next, trail); err != nil {
				return err
			}
		}
		state[name] = done
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(d.Workloads)) {
		if err := visit(name, nil); err != nil {
			return err
		}
	}
	return nil
}

func (d document) checkHostPorts() error {
	owners := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(d.Workloads)) {
		if d.Workloads[name].Container == nil {
			continue
		}
		for _, port := range d.Workloads[name].Container.Ports {
			protocol := port.Protocol
			if protocol == "" {
				protocol = "tcp"
			}
			key := fmt.Sprintf("%d/%s", port.Host, protocol)
			if owner, used := owners[key]; used {
				return fmt.Errorf("host port %s is used by %s and %s", key, owner, name)
			}
			owners[key] = name
		}
	}
	return nil
}
