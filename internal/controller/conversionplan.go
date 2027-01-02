package controller

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// conversionPlan is a conversion that did not start yet.
type conversionPlan struct {
	store.Conversion
	draft      *conversionDraft
	node       store.Node
	manifest   string
	revision   uint64
	warnings   []string
	newSecrets []string
	backedUp   []string
}

// newConversion writes the manifest of the new containers.
func (s stackService) newConversion(ctx context.Context, tx *store.Tx, name, target string, settings map[string]model.ContainerSettings) (plan conversionPlan, err error) {
	stack, node, workloads, err := s.stack(ctx, tx, name, store.RoleAdmin)
	if err != nil {
		return plan, err
	}
	if err := s.checkHold(node); err != nil {
		return plan, err
	}
	updating, err := isUpdating(tx, name)
	if err != nil {
		return plan, err
	}
	if updating {
		return plan, invalid("an app of the stack %s is being updated", name)
	}
	plan.node, plan.revision, plan.Stack, plan.OldVolumes = node, stack.Revision, name, stack.Volumes
	draft := &conversionDraft{stack: stack, workloads: workloads, settings: settings, secrets: map[string][]byte{}}
	plan.draft = draft
	var ids []string
	for _, workload := range workloads {
		intent := workload.Intent
		if problem := conversionProblem(workload); problem != "" {
			return plan, invalid("%s/%s %s", name, intent.Name, problem)
		}
		if !intent.TakesOver() {
			continue
		}
		live, fresh, _ := s.fleet.observed(node.ID, intent.WorkloadID)
		if !fresh || live.status.ObservedGeneration != intent.Generation || !live.status.Converged || live.status.Blocked || live.status.Health == model.HealthUnhealthy {
			return plan, invalid("wait for a fresh, settled state and check the health of %s/%s before conversion", name, intent.Name)
		}
		if _, found := settings[takeoverID(intent)]; !found {
			return plan, invalid("the containers of %s changed at the same time. Try again", name)
		}
		intent.ForceStop, intent.ResolveOperation = false, ""
		plan.Old, ids = append(plan.Old, intent), append(ids, intent.WorkloadID)
	}
	if draft.peaks, err = s.memoryPeaks(ctx, node.ID, ids); err != nil {
		return plan, err
	}
	if draft.saved, err = s.secretValues(tx); err != nil {
		return plan, err
	}
	targets, err := tx.BackupTargets()
	if err != nil {
		return plan, err
	}
	if target == "" && len(targets) == 1 {
		target = targets[0].Name
	}
	draft.stack.Volumes = slices.Clone(draft.stack.Volumes)
	draft.convert(target)
	plan.manifest, err = exportStack(draft.stack, node, draft.workloads)
	return plan, err
}

func conversionProblem(workload store.Workload) string {
	switch intent := workload.Intent; {
	case intent.IsVM():
		return "is a VM, and Firekeeper cannot back up the stack with it. Put the containers into a stack of their own"
	case intent.Desired == model.DesiredRemoved:
		return "is still being removed"
	case intent.TakesOver() && isUnseen(workload):
		return "just changed. Try again in a moment"
	case intent.TakesOver() && workload.Status.Blocked:
		return "has the problem " + string(workload.Status.Reason) + ". Solve this first"
	}
	return ""
}

func (c *Controller) secretValues(tx *store.Tx) (map[string][]byte, error) {
	secrets, err := tx.Secrets()
	if err != nil {
		return nil, err
	}
	values := map[string][]byte{}
	for _, secret := range secrets {
		if values[secret.Name], err = c.secrets.open(secret.Name, secret.Encrypted); err != nil {
			return nil, err
		}
	}
	return values, nil
}

func (c *Controller) saveNewSecrets(tx *store.Tx, values map[string][]byte, names []string) error {
	for _, name := range names {
		if !secretName.MatchString(name) || len(values[name]) > maximumSecret {
			return invalid("the secret %s is too large or has no valid name", name)
		}
		if _, err := tx.SaveSecret(name, c.secrets.seal(name, values[name])); err != nil {
			return err
		}
		if err := tx.AddEvent(store.Event{Kind: "secret.set", Message: "the secret " + name + " comes from an existing container"}); err != nil {
			return err
		}
	}
	return nil
}

// checkConversion compares the manifest, which a person can have changed, with the draft and the node. The function
// prepares the new secrets.
func (s stackService) checkConversion(ctx context.Context, tx *store.Tx, plan *conversionPlan, prepare func(manifest.Stack, []string) (manifest.Stack, error)) error {
	if len(plan.draft.problems) > 0 {
		return invalid("%s", strings.Join(plan.draft.problems, "; "))
	}
	stacks, err := parseManifest(plan.manifest)
	if err != nil {
		return err
	}
	if len(stacks) != 1 || stacks[0].Name != plan.Stack || stacks[0].Node != plan.node.Name {
		return invalid("the manifest must have the stack %s on the node %s, and no other", plan.Stack, plan.node.Name)
	}
	wanted := stacks[0]
	for _, drafted := range plan.draft.workloads {
		if drafted.Intent.Replaces == "" {
			continue
		}
		index := slices.IndexFunc(wanted.Workloads, func(workload manifest.Workload) bool { return workload.Intent.Name == drafted.Intent.Name })
		if index < 0 || wanted.Workloads[index].Intent.Container == nil || wanted.Workloads[index].Intent.Container.Image != drafted.Intent.Container.Image {
			return invalid("%s/%s must keep the image %s until the new container works. Its old one could not read the data of another version", plan.Stack, drafted.Intent.Name, drafted.Intent.Container.Image)
		}
		intent := &wanted.Workloads[index].Intent
		intent.Replaces = drafted.Intent.Replaces
		if !plan.draft.keepsWritableMounts(*intent) {
			return invalid("%s/%s must keep the source and path of every writable mount during conversion. Change storage separately", plan.Stack, intent.Name)
		}
	}
	plan.newSecrets = plan.draft.newSecrets(wanted)
	if wanted, err = prepare(wanted, plan.newSecrets); err != nil {
		return err
	}
	planned, err := s.planOn(ctx, tx, wanted, plan.node, false)
	if err != nil {
		return err
	}
	return plan.take(planned)
}

// take keeps what the job needs from the plan of the manifest.
func (p *conversionPlan) take(planned stackPlan) error {
	for _, change := range planned.changes {
		switch {
		case change.intent.Replaces != "" && slices.ContainsFunc(p.Old, func(old model.Intent) bool { return old.WorkloadID == change.intent.WorkloadID }):
			p.New = append(p.New, change.intent)
		case change.kind == pb.PlannedChange_PLANNED_CHANGE_CREATE || change.kind == pb.PlannedChange_PLANNED_CHANGE_UPDATE:
			return invalid("only the existing containers change now. Change %s later with fk apply", change.intent.Name)
		}
	}
	if planned.rulesChanged || planned.linksChanged || planned.previewsChanged || planned.replaceableChanged {
		return invalid("only the existing containers change now. Change the links, the previews and the replacement later with fk apply")
	}
	slices.SortFunc(p.New, func(a, b model.Intent) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(p.Old, func(a, b model.Intent) int { return strings.Compare(a.Name, b.Name) })
	p.Volumes, p.Backup, p.warnings = planned.volumes, planned.backup, planned.warnings
	for _, volume := range p.Volumes {
		switch {
		case p.Backup != nil && !slices.Contains(p.Backup.Exclude, volume.Name):
			p.backedUp = append(p.backedUp, volume.Name)
		case p.writes(volume.Name) && p.Backup == nil:
			return invalid("the containers change the volume %s, so the manifest needs `backup` with a target", volume.Name)
		case p.writes(volume.Name):
			p.warnings = append(p.warnings, "the volume "+volume.Name+" gets no backup before the change")
		}
	}
	return nil
}

// Count each selected directory once. An edited plan may name storage the agent never measured.
func (p *conversionPlan) backupSourceBytes() *int64 {
	sizes := map[string]int64{}
	for _, settings := range p.draft.settings {
		for _, mount := range settings.Mounts {
			if dir := mount.Volume.Place(); dir != "" && mount.AllocatedBytes != nil && *mount.AllocatedBytes >= 0 {
				sizes[dir] = max(sizes[dir], *mount.AllocatedBytes)
			}
		}
	}
	var total int64
	for _, volume := range p.Volumes {
		if !slices.Contains(p.backedUp, volume.Name) {
			continue
		}
		size, ok := sizes[volume.Place()]
		if !ok || size > math.MaxInt64-total {
			return nil
		}
		total += size
	}
	return &total
}

func (p *conversionPlan) writes(volume string) bool {
	return slices.ContainsFunc(p.New, func(intent model.Intent) bool {
		return slices.ContainsFunc(intent.Container.Mounts, func(mount model.Mount) bool { return mount.Volume == volume && !mount.ReadOnly })
	})
}

// withoutSecrets lets a plan check a stack whose new secrets only the start saves.
func withoutSecrets(stack manifest.Stack, names []string) (manifest.Stack, error) {
	stack.Workloads = slices.Clone(stack.Workloads)
	for index := range stack.Workloads {
		intent := &stack.Workloads[index].Intent
		if intent.Container == nil {
			continue
		}
		container := *intent.Container
		container.Environment = maps.Clone(container.Environment)
		maps.DeleteFunc(container.Environment, func(_ string, value model.Value) bool { return slices.Contains(names, value.Secret) })
		container.Mounts = slices.DeleteFunc(slices.Clone(container.Mounts), func(mount model.Mount) bool { return slices.Contains(names, mount.Secret) })
		intent.Container = &container
	}
	return stack, nil
}
