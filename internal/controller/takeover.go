package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const maximumWorkloadName = 32

var noNameCharacters = regexp.MustCompile(`[^a-z0-9]+`)

// DraftTakeover writes a manifest for existing containers. Plan and Apply then treat it as any other one.
func (s discoveryService) DraftTakeover(ctx context.Context, request *connect.Request[pb.DraftTakeoverRequest]) (*connect.Response[pb.DraftTakeoverResponse], error) {
	response := &pb.DraftTakeoverResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		node, containers, err := s.takeoverTargets(ctx, tx, request.Msg.GetIds())
		if err != nil {
			return err
		}
		stack := store.Stack{Name: request.Msg.GetStack(), NodeID: node.ID}
		if stack.Name == "" {
			stack.Name = stackNameOf(containers)
		}
		saved, err := tx.Stack(stack.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		var workloads []store.Workload
		if err == nil {
			if saved.NodeID != node.ID {
				return invalid("the stack %s runs on another node. Choose another name for the stack", stack.Name)
			}
			stack = saved
			if workloads, err = tx.Workloads(stack.Name); err != nil {
				return err
			}
		}
		response.Manifest, err = exportStack(stack, node, append(workloads, takeovers(stack.Name, containers, workloads)...))
		return err
	})
	return connect.NewResponse(response), err
}

// takeoverTargets returns the discovered containers, which must be on one node.
func (s discoveryService) takeoverTargets(ctx context.Context, tx *store.Tx, ids []string) (node store.Node, containers []model.Discovered, err error) {
	if len(ids) == 0 {
		return node, nil, invalid("name at least one discovered container")
	}
	for _, id := range ids {
		home, workload, _, err := s.findDiscovered(tx, id)
		if err != nil {
			return node, nil, err
		}
		if err := callerOf(ctx).require(store.RoleAdmin, home.ID, ""); err != nil {
			return node, nil, err
		}
		switch {
		case node.ID != "" && node.ID != home.ID:
			return node, nil, invalid("the containers are on different nodes, and a stack runs on one")
		case workload.Kind == model.DiscoveredVM:
			return node, nil, invalid("%s is a VM. Write its UUID in a manifest, as the manifest reference shows", workload.Name)
		case workload.RuntimeID == "":
			return node, nil, invalid("the agent of %s is too old for this. Run: fk upgrade", home.Name)
		case workload.TakeoverProblem != "":
			return node, nil, invalid("Firekeeper cannot manage %s: %s", workload.Name, workload.TakeoverProblem)
		}
		node, containers = home, append(containers, workload)
	}
	return node, containers, nil
}

func takeovers(stack string, containers []model.Discovered, present []store.Workload) []store.Workload {
	used := map[string]bool{}
	for _, workload := range present {
		used[workload.Intent.Name] = true
	}
	var result []store.Workload
	for _, container := range containers {
		name := freeName(workloadNameOf(container), maximumWorkloadName, func(name string) bool { return used[name] })
		used[name] = true
		desired := model.DesiredRunning
		if container.State == model.ObservedStopped || container.State == model.ObservedCreated {
			desired = model.DesiredStopped
		}
		result = append(result, store.Workload{Intent: model.Intent{
			Stack: stack, Name: name, Desired: desired, StopTimeout: model.Duration(model.DefaultContainerStopTimeout),
			Container: &model.Container{Existing: &model.ExistingContainer{ID: container.RuntimeID, RestartPolicy: container.RestartPolicy}},
		}})
	}
	return result
}

// freeName adds a number to a name that is in use.
func freeName(base string, maximum int, used func(name string) bool) string {
	name := base
	for number := 2; used(name); number++ {
		suffix := fmt.Sprintf("-%d", number)
		name = strings.TrimRight(base[:min(len(base), maximum-len(suffix))], "-") + suffix
	}
	return name
}

func stackNameOf(containers []model.Discovered) string {
	if project := containers[0].ComposeProject; project != "" {
		return validName(project)
	}
	return validName(containers[0].Name)
}

// workloadNameOf shortens the names that compose gives, such as shop-web-1.
func workloadNameOf(container model.Discovered) string {
	name := container.Name
	if project := container.ComposeProject; project != "" {
		for _, separator := range []string{"-", "_"} {
			if rest, found := strings.CutPrefix(name, project+separator); found {
				name = strings.TrimSuffix(rest, separator+"1")
			}
		}
	}
	return validName(name)
}

func validName(text string) string {
	name := strings.Trim(noNameCharacters.ReplaceAllString(strings.ToLower(text), "-"), "-")
	name = strings.TrimRight(name[:min(len(name), maximumWorkloadName)], "-")
	if name == "" {
		return "app"
	}
	return name
}

func takeoverID(intent model.Intent) string {
	if !intent.TakesOver() {
		return ""
	}
	return intent.Container.Existing.ID
}

func (c plannedChange) takesOver() bool {
	return c.kind == pb.PlannedChange_PLANNED_CHANGE_CREATE && c.intent.TakesOver()
}

// takesPolicy returns the restart policy that the change switches off, or "".
func (c plannedChange) takesPolicy() string {
	if !c.takesOver() || c.intent.Container.Existing.RestartPolicy == model.RestartNever {
		return ""
	}
	return c.intent.Container.Existing.RestartPolicy
}

// checkTakeovers refuses two workloads with one container. One that is still being given back counts too, and one whose
// place a new container took, because both have the same data.
func (p *stackPlan) checkTakeovers(others []store.Workload) error {
	owners := map[string]model.Intent{}
	for _, other := range others {
		if id := cmp.Or(takeoverID(other.Intent), other.Intent.Replaces); id != "" {
			owners[id] = other.Intent
		}
	}
	for _, change := range p.changes {
		id := takeoverID(change.intent)
		if id == "" {
			continue
		}
		if owner, taken := owners[id]; taken && owner.WorkloadID != change.intent.WorkloadID {
			return invalid("%s/%s and %s/%s name the same container", owner.Stack, owner.Name, p.name, change.intent.Name)
		}
		owners[id] = change.intent
	}
	return nil
}

// endObservation forgets the observed entry of a container that became a workload.
func endObservation(tx *store.Tx, nodeID string, intent model.Intent) error {
	if !intent.TakesOver() {
		return nil
	}
	known, err := tx.Observed(nodeID)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(known, func(observed store.Observed) bool { return observed.Workload.RuntimeID == takeoverID(intent) })
	if index < 0 {
		return nil
	}
	return tx.DeleteObserved(known[index].ID)
}

// memoryLimit returns the limit of a discovered container, or zero.
func (d *discoveries) memoryLimit(nodeID, runtimeID string) int64 {
	for _, workload := range d.of(nodeID).workloads {
		if workload.RuntimeID == runtimeID {
			return workload.MemoryLimitBytes
		}
	}
	return 0
}
