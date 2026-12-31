package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/compose"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// stackPlan compares a manifest with the saved stack. Plan shows it, and Apply saves it.
type stackPlan struct {
	rules        model.Placement
	rulesChanged bool
	name         string
	node         store.Node
	revision     uint64
	volumes      []model.Volume
	changes      []plannedChange
	changed      bool
	warnings     []string
	// backup is nil for a stack without backups.
	backup        *model.BackupPolicy
	backupChanged bool
	links         []model.Link
	linksChanged  bool
	// previews is how many open pull requests get a copy of the stack.
	previews        int
	previewsChanged bool
	// replaceable lets another node run a second copy of the stack when its node is lost.
	replaceable        bool
	replaceableChanged bool
	// placement says why Firekeeper chose the node. It is empty when a person did.
	placement    string
	alternatives []string
	// freeBytes is the memory that is left on the node after the plan.
	freeBytes int64
	// cloudflare is the last known state of the account.
	cloudflare *pb.Cloudflare
}

type plannedChange struct {
	kind   pb.PlannedChange
	intent model.Intent
	fields []string
	// variables are the changes of the environment behind the fields.
	variables variableNames
}

type variableNames struct{ added, changed, removed []string }

// changedVariables names what a person can lose when the manifest is older than the variables.
func changedVariables(old, wanted model.Intent) (names variableNames) {
	if old.Container == nil || wanted.Container == nil {
		return names
	}
	before, after := old.Container.Environment, wanted.Container.Environment
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if value, found := before[name]; !found {
			names.added = append(names.added, name)
		} else if value != after[name] {
			names.changed = append(names.changed, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if _, found := after[name]; !found {
			names.removed = append(names.removed, name)
		}
	}
	return names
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

func (c *Controller) planStack(ctx context.Context, tx *store.Tx, wanted manifest.Stack, pull bool) (stackPlan, error) {
	if wanted.Node == "" {
		return c.placeStack(ctx, tx, wanted, pull)
	}
	node, err := tx.Node(wanted.Node)
	if errors.Is(err, store.ErrNotFound) {
		return stackPlan{}, invalid("the node %q does not exist", wanted.Node)
	}
	if err != nil {
		return stackPlan{}, err
	}
	return c.planOn(ctx, tx, wanted, node, pull)
}

func (c *Controller) planOn(ctx context.Context, tx *store.Tx, wanted manifest.Stack, node store.Node, pull bool) (stackPlan, error) {
	if !node.Approved {
		return stackPlan{}, invalid("the node %s is not approved", node.Name)
	}
	if err := checkLabels(wanted.Placement, node); err != nil {
		return stackPlan{}, err
	}
	plan := stackPlan{rules: wanted.Placement, name: wanted.Name, node: node, links: wanted.Links, previews: wanted.Previews, replaceable: wanted.ReplaceOnUnreachable, cloudflare: c.publicNames.status.Load()}
	saved, err := tx.Stack(wanted.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return stackPlan{}, err
	}
	if saved.Revision == 0 && c.fleet.node(node.ID).inMaintenance() {
		return stackPlan{}, invalid("the node %s is in maintenance", node.Name)
	}
	plan.revision = saved.Revision
	if err := checkProcedures(tx, wanted.Name); err != nil {
		return stackPlan{}, err
	}
	if saved.Revision > 0 && saved.NodeID != node.ID {
		return stackPlan{}, invalid("the stack %s runs on another node. Move it first: fk move %s --to %s", wanted.Name, wanted.Name, node.Name)
	}
	workloads, err := tx.Workloads(wanted.Name)
	if err != nil {
		return stackPlan{}, err
	}
	if err := placeVolumes(&wanted, saved, node, ctx.Value(previewContext{}) != nil); err != nil {
		return stackPlan{}, err
	}
	plan.volumes = keepVolumes(wanted, workloads)
	if plan.rules.Storage != "" || plan.rules.Location != "" {
		name, loc := storageLocation(node, plan.rules)
		for _, v := range plan.volumes {
			if !v.Managed || v.Preview {
				continue
			}
			if path.Dir(path.Dir(v.Directory)) != loc.Directory {
				plan.warnings = append(plan.warnings, "the volume "+v.Name+" stays in "+v.Directory+". Changing placement does not move data")
			} else if plan.rules.Storage != "" && plan.rules.Storage != loc.Class {
				plan.warnings = append(plan.warnings, "location "+name+" does not match the preferred storage class "+plan.rules.Storage)
				break
			}
		}
	}
	plan.backup = keepDumps(wanted, saved, workloads)
	plan.backupChanged = !reflect.DeepEqual(saved.Backup, plan.backup)
	if saved.Backup != nil && plan.backup == nil {
		plan.warnings = append(plan.warnings, "the stack has no backups any more. The present ones stay")
	}
	plan.changed = saved.Revision == 0 || !slices.Equal(saved.Volumes, plan.volumes) || plan.backupChanged
	existing, imageVolumes := map[string]model.Intent{}, map[string][]string{}
	for _, workload := range workloads {
		existing[workload.Intent.Name] = workload.Intent
		imageVolumes[workload.Intent.Name] = workload.Status.Instance.ImageVolumes
	}
	public := isPublic(wanted, workloads)
	for _, workload := range wanted.Workloads {
		if container := workload.Intent.Container; container != nil {
			if public && container.Existing != nil && !container.LAN {
				return stackPlan{}, invalid("%s/%s needs container.lan: true, because an app of this stack is public and Firekeeper cannot keep an existing container away from your local network", wanted.Name, workload.Intent.Name)
			}
			container.Isolate = container.Isolate || public && container.Existing == nil && !container.LAN && container.Build == nil && workload.Intent.Route == nil
		}
		change, err := planWorkload(existing, workload, pull)
		if err != nil {
			return stackPlan{}, err
		}
		if warning := vmWarning(existing[workload.Intent.Name], change.intent); warning != "" {
			plan.warnings = append(plan.warnings, warning)
		}
		if container := workload.Intent.Container; container != nil && container.Build != nil {
			for _, name := range slices.Sorted(maps.Keys(container.Build.Environment)) {
				if compose.IsSecret(name, container.Build.Environment[name]) {
					plan.warnings = append(plan.warnings, name+" in the build settings of "+workload.Intent.Name+" looks like a secret. Everybody who sees the stack can read it, and it can stay in the image")
				}
			}
			if tests := container.Build.Tests; tests != nil {
				for _, name := range tests.Databases {
					if _, err := testDatabase(wanted.Name, wanted.Workloads, workloads, name); err != nil {
						return stackPlan{}, err
					}
				}
				for _, name := range slices.Sorted(maps.Keys(tests.Environment)) {
					if compose.IsSecret(name, tests.Environment[name]) {
						plan.warnings = append(plan.warnings, name+" in the tests of "+workload.Intent.Name+" looks like a secret. Everybody who sees the stack can read it")
					}
				}
			}
		}
		if policy := change.takesPolicy(); policy != "" {
			plan.warnings = append(plan.warnings, "Firekeeper switches off the restart policy "+policy+" of "+workload.Intent.Name+", because it starts the container itself. `fk rm` puts it back")
		}
		if paths := imageVolumes[workload.Intent.Name]; len(paths) > 0 && change.replacesContainer() {
			plan.warnings = append(plan.warnings, "the container of "+workload.Intent.Name+" keeps data in "+strings.Join(paths, " and ")+
				", outside the volumes of the stack. The new container starts without this data. It stays on the host in a volume of the runtime")
		}
		plan.changes = append(plan.changes, change)
		plan.changed = plan.changed || change.kind != pb.PlannedChange_PLANNED_CHANGE_NONE
	}
	for _, workload := range leftOut(wanted, workloads) {
		plan.changes = append(plan.changes, plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_NOT_IN_MANIFEST, intent: workload.Intent})
	}
	if err := plan.planLinks(tx, saved.Links); err != nil {
		return stackPlan{}, err
	}
	plan.previewsChanged = saved.Previews != plan.previews
	plan.rulesChanged = !reflect.DeepEqual(saved.Placement, plan.rules)
	plan.replaceableChanged = saved.ReplaceOnUnreachable != plan.replaceable
	plan.changed = plan.changed || plan.rulesChanged || plan.linksChanged || plan.previewsChanged || plan.replaceableChanged
	if err := plan.check(tx); err != nil {
		return stackPlan{}, err
	}
	return plan, c.checkMemory(ctx, tx, &plan)
}

// placeVolumes gives a directory to each volume that has none. A saved volume keeps its directory. It copies what it changes,
// because the same manifest can have a plan for each node.
func placeVolumes(wanted *manifest.Stack, saved store.Stack, node store.Node, forPreview bool) error {
	rules := wanted.Placement
	if forPreview {
		rules = model.Placement{}
	}
	name, loc := storageLocation(node, rules)
	placed := map[string]model.Volume{}
	wanted.Volumes, wanted.Workloads = slices.Clone(wanted.Volumes), slices.Clone(wanted.Workloads)
	for index, volume := range wanted.Volumes {
		if !volume.Managed {
			continue
		}
		before := slices.IndexFunc(saved.Volumes, func(other model.Volume) bool { return other.Name == volume.Name })
		switch {
		case before >= 0 && !saved.Volumes[before].Managed:
			return invalid("the volume %s of %s is in %s. Name this place in the manifest, as `fk export` does", volume.Name, wanted.Name, saved.Volumes[before].Place())
		case before >= 0:
			volume = saved.Volumes[before]
		case loc.Directory == "" && name != "default":
			return invalid("the node %s has no available storage location %s", node.Name, name)
		case loc.Directory == "":
			return invalid("the node %s cannot create the volume %s, because its agent is too old or its disk has no UUID. Create a directory with `firekeeper-agent volume create`, and name it in the manifest", node.Name, volume.Name)
		default:
			volume.Directory = path.Join(loc.Directory, wanted.Name, volume.Name)
			volume.FilesystemUUID, volume.Preview = loc.Filesystem, forPreview
		}
		wanted.Volumes[index], placed[volume.Name] = volume, volume
	}
	for position := range wanted.Workloads {
		intent := &wanted.Workloads[position].Intent
		intent.Volumes = slices.Clone(intent.Volumes)
		for index, volume := range intent.Volumes {
			if volume.Managed {
				intent.Volumes[index] = placed[volume.Name]
			}
		}
	}
	return nil
}

// keepVolumes adds the volumes of the workloads that the manifest leaves out, because these workloads continue.
func keepVolumes(wanted manifest.Stack, saved []store.Workload) []model.Volume {
	volumes := slices.Clone(wanted.Volumes)
	for _, workload := range leftOut(wanted, saved) {
		for _, volume := range workload.Intent.Volumes {
			if !slices.ContainsFunc(volumes, func(other model.Volume) bool { return other.Name == volume.Name }) {
				volumes = append(volumes, volume)
			}
		}
	}
	slices.SortFunc(volumes, func(a, b model.Volume) int { return strings.Compare(a.Name, b.Name) })
	return volumes
}

// keepDumps adds the dumps of the workloads that the manifest leaves out.
func keepDumps(wanted manifest.Stack, saved store.Stack, workloads []store.Workload) *model.BackupPolicy {
	if wanted.Backup == nil || saved.Backup == nil {
		return wanted.Backup
	}
	policy := *wanted.Backup
	for _, workload := range leftOut(wanted, workloads) {
		if command, found := saved.Backup.Dumps[workload.Intent.Name]; found {
			policy.Dumps = maps.Clone(policy.Dumps)
			if policy.Dumps == nil {
				policy.Dumps = map[string][]string{}
			}
			policy.Dumps[workload.Intent.Name] = command
		}
	}
	return &policy
}

// leftOut returns the workloads that continue although the manifest does not name them.
func leftOut(wanted manifest.Stack, saved []store.Workload) []store.Workload {
	return slices.DeleteFunc(slices.Clone(saved), func(workload store.Workload) bool {
		listed := slices.ContainsFunc(wanted.Workloads, func(other manifest.Workload) bool { return other.Intent.Name == workload.Intent.Name })
		return listed || workload.Intent.Desired == model.DesiredRemoved
	})
}

// isPublic reports whether an app of the stack is open to the internet. A workload that the manifest leaves out continues,
// so it counts too.
func isPublic(wanted manifest.Stack, saved []store.Workload) bool {
	for _, workload := range wanted.Workloads {
		if route := workload.Intent.Route; route != nil && route.IsPublic() {
			return true
		}
	}
	return slices.ContainsFunc(leftOut(wanted, saved), func(workload store.Workload) bool {
		return workload.Intent.Route != nil && workload.Intent.Route.IsPublic()
	})
}

func (c plannedChange) replacesContainer() bool {
	return c.kind == pb.PlannedChange_PLANNED_CHANGE_UPDATE && c.intent.Container != nil && !c.intent.TakesOver() && c.intent.ContainerGeneration == 0 && c.intent.Desired == model.DesiredRunning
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
	if err := checkVMChange(old, intent); err != nil {
		return plannedChange{}, err
	}
	if id := takeoverID(old); id != takeoverID(intent) && (id == "" || id != intent.Replaces) {
		return plannedChange{}, invalid("%s/%s cannot change to or from an existing container. Run `fk convert %s` to get new containers in the place of the existing ones", intent.Stack, intent.Name, intent.Stack)
	}
	intent.WorkloadID, intent.Generation, intent.Restart = old.WorkloadID, old.Generation, old.Restart
	intent.ContainerGeneration, intent.Replaces = old.ContainerGeneration, cmp.Or(intent.Replaces, old.Replaces)
	if !wanted.StateSet {
		intent.Desired = old.Desired
	}
	// A forced stop and a resolution belong to one generation. They are no configuration.
	old.ForceStop, old.ResolveOperation = false, ""
	if intent.Container != nil {
		configuration := *intent.Container
		configuration.Pull = old.Container.Pull
		if configuration.Build != nil {
			configuration.Image = old.Container.Image // only a deploy changes it
		} else if pull && !intent.TakesOver() {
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
	intent.NextGeneration()
	// Only the router uses the route, but the first one can isolate the container. A build uses its settings only later, and
	// the agent sends the calls.
	if intent.Container != nil && !slices.ContainsFunc(fields, needsContainer) && intent.Isolated() == old.Isolated() {
		intent.ContainerGeneration = old.InstanceGeneration()
	}
	return plannedChange{kind: pb.PlannedChange_PLANNED_CHANGE_UPDATE, intent: intent, fields: fields, variables: changedVariables(old, intent)}, nil
}

func needsContainer(field string) bool {
	return field != "route" && field != "calls" && field != "container.build"
}

// changesRepository reports whether the workload gets its source from another place on GitHub.
func (c plannedChange) changesRepository() bool {
	container := c.intent.Container
	return container != nil && container.Build != nil && container.Build.GitHub != nil &&
		(c.kind == pb.PlannedChange_PLANNED_CHANGE_CREATE || slices.Contains(c.fields, "container.build"))
}

// check compares the plan with everything else on the node.
func (p *stackPlan) check(tx *store.Tx) error {
	others, err := tx.NodeWorkloads(p.node.ID)
	if err != nil {
		return err
	}
	intents := p.together(others)
	if len(intents) > 64 {
		return invalid("the node %s would have %d workloads, and the limit is 64", p.node.Name, len(intents))
	}
	if err := checkPorts(intents); err != nil {
		return err
	}
	if err := p.checkTakeovers(others); err != nil {
		return err
	}
	if err := p.checkRoutes(tx); err != nil {
		return err
	}
	if err := p.checkBackup(tx, intents); err != nil {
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
	return nil
}

func (p *stackPlan) checkBackup(tx *store.Tx, intents []model.Intent) error {
	if p.backup == nil {
		return nil
	}
	if slices.ContainsFunc(intents, func(intent model.Intent) bool { return intent.Stack == p.name && intent.IsVM() }) {
		return invalid("the stack %s has a VM, and Firekeeper cannot back up VMs yet", p.name)
	}
	if slices.ContainsFunc(intents, func(intent model.Intent) bool { return intent.Stack == p.name && intent.TakesOver() }) {
		return invalid("the stack %s has an existing container, and Firekeeper cannot back up its data yet. Put it into a stack without backups", p.name)
	}
	targets, err := tx.BackupTargets()
	if err == nil && !slices.ContainsFunc(targets, func(target store.BackupTarget) bool { return target.Name == p.backup.Target }) {
		return invalid("the backup target %s does not exist. Add it with: fk backup target set --help", p.backup.Target)
	}
	return err
}

// together returns the given intents after the plan.
func (p *stackPlan) together(saved []store.Workload) []model.Intent {
	planned := map[string]bool{}
	var intents []model.Intent
	for _, change := range p.changes {
		planned[change.intent.WorkloadID] = true
		intents = append(intents, change.intent)
	}
	for _, other := range saved {
		if !planned[other.Intent.WorkloadID] && other.Intent.Desired != model.DesiredRemoved {
			intents = append(intents, other.Intent)
		}
	}
	return intents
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

// save writes the plan and returns the new job IDs.
func (p stackPlan) save(tx *store.Tx) ([]string, error) {
	if !p.changed {
		return nil, nil
	}
	if err := tx.SaveStack(store.Stack{Placement: p.rules, Name: p.name, NodeID: p.node.ID, Volumes: p.volumes, Backup: p.backup, Links: p.links, Previews: p.previews, ReplaceOnUnreachable: p.replaceable}, p.revision); err != nil {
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
		if err := endObservation(tx, p.node.ID, change.intent); err != nil {
			return nil, err
		}
	}
	return jobs, tx.AddEvent(store.Event{
		Kind: "stack.applied", Node: p.node.Name, Stack: p.name, Message: fmt.Sprintf("%d of %d workloads changed", len(jobs), len(p.changes)),
	})
}

func (p stackPlan) message() *pb.StackPlan {
	message := &pb.StackPlan{Stack: p.name, Node: p.node.Name, Revision: p.revision, Warnings: p.warnings, ChangesBackup: p.backupChanged, ChangesPlacement: p.rulesChanged, Placement: p.placement, Alternatives: p.alternatives, ChangesLinks: p.linksChanged, ChangesPreviews: p.previewsChanged, ChangesReplacement: p.replaceableChanged}
	for _, change := range p.changes {
		message.Workloads = append(message.Workloads, &pb.PlannedWorkload{
			Name: change.intent.Name, Change: change.kind, Fields: change.fields, Desired: desiredState(change.intent.Desired),
			ReplacesContainer: change.replacesContainer(),
			AddedVariables:    change.variables.added, ChangedVariables: change.variables.changed, RemovedVariables: change.variables.removed,
		})
	}
	return message
}
