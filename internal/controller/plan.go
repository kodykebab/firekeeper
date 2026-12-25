package controller

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// stackPlan compares a manifest with the saved stack. Plan shows it, and Apply saves it.
type stackPlan struct {
	name     string
	node     store.Node
	revision uint64
	volumes  []model.Volume
	changes  []plannedChange
	changed  bool
	warnings []string
}

type plannedChange struct {
	kind   pb.PlannedChange
	intent model.Intent
	fields []string
}

func parseManifest(text string) ([]manifest.Stack, error) {
	if len(text) > 256<<10 {
		return nil, invalid("the manifest is larger than 256 KiB")
	}
	stacks, err := manifest.Parse(strings.NewReader(text))
	if err != nil {
		return nil, invalid("%v", err)
	}
	return stacks, nil
}

func planStack(tx *store.Tx, wanted manifest.Stack, pull bool) (stackPlan, error) {
	node, err := tx.Node(wanted.Node)
	if errors.Is(err, store.ErrNotFound) {
		return stackPlan{}, invalid("the node %q does not exist", wanted.Node)
	}
	if err != nil {
		return stackPlan{}, err
	}
	if !node.Approved {
		return stackPlan{}, invalid("the node %s is not approved", node.Name)
	}
	plan := stackPlan{name: wanted.Name, node: node, volumes: wanted.Volumes}
	saved, err := tx.Stack(wanted.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return stackPlan{}, err
	}
	plan.revision = saved.Revision
	if saved.Revision > 0 && saved.NodeID != node.ID {
		return stackPlan{}, invalid("the stack %s runs on another node, and v0.1 cannot move it", wanted.Name)
	}
	plan.changed = saved.Revision == 0 || !slices.Equal(saved.Volumes, wanted.Volumes)
	workloads, err := tx.Workloads(wanted.Name)
	if err != nil {
		return stackPlan{}, err
	}
	existing := map[string]model.Intent{}
	for _, workload := range workloads {
		existing[workload.Intent.Name] = workload.Intent
	}
	for _, workload := range wanted.Workloads {
		change, err := planWorkload(existing, workload, pull)
		if err != nil {
			return stackPlan{}, err
		}
		plan.changes = append(plan.changes, change)
		plan.changed = plan.changed || change.kind != pb.PlannedChange_PLANNED_CHANGE_NONE
		delete(existing, workload.Intent.Name)
	}
	for _, workload := range workloads {
		if _, absent := existing[workload.Intent.Name]; absent && workload.Intent.Desired != model.DesiredRemoved {
			plan.changes = append(plan.changes, plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_NOT_IN_MANIFEST, intent: workload.Intent})
		}
	}
	return plan, plan.check(tx)
}

func planWorkload(existing map[string]model.Intent, wanted manifest.Workload, pull bool) (plannedChange, error) {
	intent := wanted.Intent
	old, exists := existing[intent.Name]
	if !exists {
		intent.WorkloadID, intent.Generation = uuid.NewString(), 1
		return plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_CREATE, intent: intent}, nil
	}
	if old.Desired == model.DesiredRemoved {
		return plannedChange{}, invalid("%s/%s is still being removed", intent.Stack, intent.Name)
	}
	if old.IsVM() != intent.IsVM() {
		return plannedChange{}, invalid("%s/%s cannot change between a container and a VM", intent.Stack, intent.Name)
	}
	intent.WorkloadID, intent.Generation, intent.Restart = old.WorkloadID, old.Generation, old.Restart
	if !wanted.StateSet {
		intent.Desired = old.Desired
	}
	// A forced stop and a resolution belong to one generation. They are no configuration.
	old.ForceStop, old.ResolveOperation = false, ""
	if intent.Container != nil {
		configuration := *intent.Container
		configuration.Pull = old.Container.Pull
		if pull {
			configuration.Pull++
		}
		intent.Container = &configuration
	}
	fields, err := intent.ChangedFields(old)
	if err != nil {
		return plannedChange{}, err
	}
	if len(fields) == 0 {
		return plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_NONE, intent: old}, nil
	}
	intent.Generation++
	return plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_UPDATE, intent: intent, fields: fields}, nil
}

// check compares the plan with everything else on the node.
func (p *stackPlan) check(tx *store.Tx) error {
	others, err := tx.NodeWorkloads(p.node.ID)
	if err != nil {
		return err
	}
	planned := map[string]bool{}
	var intents []model.Intent
	for _, change := range p.changes {
		planned[change.intent.WorkloadID] = true
		intents = append(intents, change.intent)
	}
	for _, other := range others {
		if !planned[other.Intent.WorkloadID] && other.Intent.Desired != model.DesiredRemoved {
			intents = append(intents, other.Intent)
		}
	}
	if len(intents) > 64 {
		return invalid("the node %s would have %d workloads, and the limit is 64", p.node.Name, len(intents))
	}
	if err := checkPorts(intents); err != nil {
		return err
	}
	secrets, err := tx.Secrets()
	if err != nil {
		return err
	}
	for _, change := range p.changes {
		for _, name := range change.intent.SecretNames() {
			if !slices.ContainsFunc(secrets, func(secret store.Secret) bool { return secret.Name == name }) {
				return invalid("%s/%s needs the secret %s, which does not exist. Run: fk secret set %s", p.name, change.intent.Name, name, name)
			}
		}
	}
	return p.checkMemory(intents)
}

func checkPorts(intents []model.Intent) error {
	owners := map[string]string{}
	for _, intent := range intents {
		if intent.Container == nil {
			continue
		}
		for _, port := range intent.Container.Ports {
			key, name := fmt.Sprintf("%d/%s", port.Host, port.Protocol), intent.Stack+"/"+intent.Name
			if owner, used := owners[key]; used {
				return invalid("%s and %s both use the host port %s", owner, name, key)
			}
			owners[key] = name
		}
	}
	return nil
}

func (p *stackPlan) checkMemory(intents []model.Intent) error {
	total := p.node.Information.MemoryBytes
	if total == 0 {
		p.warnings = append(p.warnings, "the memory of the node is not known yet, so nothing checked the limits")
		return nil
	}
	reserve := max(1<<30, total/10)
	var needed int64
	for _, intent := range intents {
		if intent.Container != nil {
			needed += intent.Container.MemoryBytes
		}
	}
	if needed+reserve > total {
		return invalid("the containers of the node need %d MiB. The node has %d MiB, and %d MiB stay reserved for the host",
			needed>>20, total>>20, reserve>>20)
	}
	return nil
}

// save writes the plan and returns the new job IDs.
func (p stackPlan) save(tx *store.Tx) ([]string, error) {
	if !p.changed {
		return nil, nil
	}
	if err := tx.SaveStack(store.Stack{Name: p.name, NodeID: p.node.ID, Volumes: p.volumes}, p.revision); err != nil {
		return nil, err
	}
	var jobs []string
	for _, change := range p.changes {
		if change.kind != pb.PlannedChange_PLANNED_CHANGE_CREATE && change.kind != pb.PlannedChange_PLANNED_CHANGE_UPDATE {
			continue
		}
		job, err := tx.SaveIntent(change.intent, "apply")
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, tx.AddEvent(store.Event{
		Kind: "stack.applied", Node: p.node.Name, Stack: p.name, Message: fmt.Sprintf("%d of %d workloads changed", len(jobs), len(p.changes)),
	})
}

func (p stackPlan) message() *pb.StackPlan {
	message := &pb.StackPlan{Stack: p.name, Node: p.node.Name, Revision: p.revision, Warnings: p.warnings}
	for _, change := range p.changes {
		message.Workloads = append(message.Workloads, &pb.PlannedWorkload{
			Name: change.intent.Name, Change: change.kind, Fields: change.fields, Desired: desiredState(change.intent.Desired),
			ReplacesContainer: change.kind == pb.PlannedChange_PLANNED_CHANGE_UPDATE && change.intent.Container != nil && change.intent.Desired == model.DesiredRunning,
		})
	}
	return message
}
