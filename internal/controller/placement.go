package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// placeStack plans a stack whose manifest names no node. A saved stack stays where it is. A new one goes to the best node
// that passes every check of a plan.
func (c *Controller) placeStack(ctx context.Context, tx *store.Tx, wanted manifest.Stack, pull bool) (stackPlan, error) {
	saved, err := tx.Stack(wanted.Name)
	if err == nil {
		node, err := tx.Node(saved.NodeID)
		if err != nil {
			return stackPlan{}, err
		}
		return c.planOn(ctx, tx, wanted, node, pull)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return stackPlan{}, err
	}
	nodes, err := tx.Nodes()
	if err != nil {
		return stackPlan{}, err
	}
	nodes = slices.DeleteFunc(nodes, func(node store.Node) bool { return !callerOf(ctx).can(store.RoleAdmin, node.ID, "") })
	if len(nodes) == 0 {
		return stackPlan{}, connect.NewError(connect.CodePermissionDenied, errors.New("name the node of the new stack. Only an admin of a node can let Firekeeper choose"))
	}
	var best *candidate
	var problems []string
	var eligible []candidate
	for _, node := range nodes {
		option, err := c.tryNode(ctx, tx, wanted, node, pull)
		if errors.Is(err, store.ErrInvalid) {
			problems = append(problems, node.Name+": "+strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
			continue
		}
		if err != nil {
			return stackPlan{}, err
		}
		eligible = append(eligible, option)
		if best == nil || option.compare(*best) < 0 {
			best = &option
		}
	}
	if best == nil {
		return stackPlan{}, invalid("no node can run the stack %s. %s", wanted.Name, strings.Join(problems, ". "))
	}
	best.plan.placement = best.strategy + " strategy, " + best.reason()
	if wanted.Placement.Storage != "" || wanted.Placement.Location != "" {
		name, loc := storageLocation(best.plan.node, wanted.Placement)
		if loc.Directory != "" {
			best.plan.placement += ", storage location " + name + " in " + loc.Directory
		}
	}
	for _, other := range eligible {
		if other.plan.node.ID != best.plan.node.ID {
			problems = append(problems, other.plan.node.Name+": "+other.reason()+"; "+best.advantage(other))
		}
	}
	best.plan.alternatives = problems
	if best.diskProblem != "" {
		best.plan.warnings = append(best.plan.warnings, best.diskProblem)
	}
	processor := best.plan.node.Information.Architecture
	if slices.ContainsFunc(nodes, func(node store.Node) bool { return node.Approved && node.Information.Architecture != processor }) {
		best.plan.warnings = append(best.plan.warnings, "your nodes have different processors. Check that each image supports "+processor)
	}
	return best.plan, nil
}

// candidate is a node that can run a new stack.
type candidate struct {
	strategy             string
	count, matches, load int
	plan                 stackPlan
	// diskProblem says why the node has little room left, or nothing.
	diskProblem string
	// staysAwake is false when the stack would keep a host awake that sleeps otherwise.
	staysAwake bool
	// asleep means that the stack would wake the host now.
	asleep bool
	// keepsBackups means that a broken disk would take the stack and its backups.
	keepsBackups bool
}

func (c *Controller) tryNode(ctx context.Context, tx *store.Tx, wanted manifest.Stack, node store.Node, pull bool) (candidate, error) {
	live := c.fleet.node(node.ID)
	asleep := live.sleeping() && node.Sleep.After > 0
	switch {
	case c.checkHold(node) != nil:
		return candidate{}, invalid("it has a recovery hold")
	case !live.online() && !asleep:
		return candidate{}, invalid("it is not online")
	case !node.Information.CreatesVMs && slices.ContainsFunc(wanted.Workloads, func(workload manifest.Workload) bool { return workload.Intent.IsVM() }):
		return candidate{}, invalid("it cannot create a VM, because it has no libvirt or an old agent")
	}
	plan, err := c.planOn(ctx, tx, wanted, node, pull)
	if err != nil {
		return candidate{}, err
	}
	option := candidate{plan: plan, asleep: asleep, staysAwake: node.Sleep.After == 0 || !slices.ContainsFunc(wanted.Workloads, func(workload manifest.Workload) bool { return needsAwakeHost(workload.Intent) })}
	if option.diskProblem, err = c.diskProblem(ctx, node, plan.rules); err != nil {
		return candidate{}, err
	}
	if err := c.rank(ctx, tx, &option); err != nil {
		return candidate{}, err
	}
	option.keepsBackups, err = c.keepsBackups(tx, plan.backup, node)
	return option, err
}

// keepsBackups reports whether the backups of a stack are on the node.
func (c *Controller) keepsBackups(tx *store.Tx, backup *model.BackupPolicy, node store.Node) (bool, error) {
	if backup == nil {
		return false, nil
	}
	targets, err := c.backupTargets(tx)
	if err != nil {
		return false, err
	}
	directory := targets[backup.Target].Directory
	return directory != nil && directory.NodeID == node.ID, nil
}

func needsAwakeHost(intent model.Intent) bool {
	return intent.Desired == model.DesiredRunning && intent.FreezeAfter == 0 && intent.Task == nil
}

// compare returns a negative number when the first node is better.
func (o candidate) compare(other candidate) int {
	better := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return -1
		}
		return 1
	}
	return cmp.Or(better(o.diskProblem == "", other.diskProblem == ""), better(o.staysAwake, other.staysAwake),
		better(!o.keepsBackups, !other.keepsBackups), better(!o.asleep, !other.asleep),
		cmp.Compare(other.matches, o.matches), o.priority(other), cmp.Compare(other.plan.freeBytes, o.plan.freeBytes), cmp.Compare(o.plan.node.Name, other.plan.node.Name))
}

func (o candidate) priority(other candidate) int {
	switch o.strategy {
	case "spread":
		return cmp.Compare(o.count, other.count)
	case "consolidate":
		if o.plan.node.Information.MemoryBytes == 0 {
			return cmp.Compare(other.plan.node.Information.MemoryBytes, int64(0))
		}
		if other.plan.node.Information.MemoryBytes == 0 {
			return -1
		}
		return cmp.Or(cmp.Compare(other.count, o.count), cmp.Compare(o.plan.freeBytes, other.plan.freeBytes))
	case "performance":
		return cmp.Compare(o.load, other.load)
	}
	return 0
}

func (o candidate) advantage(other candidate) string {
	switch {
	case other.diskProblem != "" && o.diskProblem == "":
		return other.diskProblem
	case o.staysAwake != other.staysAwake:
		return "choosing it prevents host sleep"
	case o.keepsBackups != other.keepsBackups:
		return "it holds the backup"
	case o.asleep != other.asleep:
		return "it needs to wake"
	case o.matches != other.matches:
		return "fewer placement preferences met"
	case o.priority(other) != 0:
		switch o.strategy {
		case "spread":
			return "more stacks already run here"
		case "consolidate":
			return "less suitable for consolidation"
		case "performance":
			return "higher or unknown CPU use"
		}
	case o.plan.freeBytes != other.plan.freeBytes:
		return "less memory remains"
	}
	return "tie resolved by node name"
}

func (o candidate) reason() string {
	if o.plan.node.Information.MemoryBytes == 0 {
		return "memory capacity unknown"
	}
	reason := fmt.Sprintf("it then has %d MiB of memory free", o.plan.freeBytes>>20)
	if o.plan.node.Sleep.After > 0 && !o.staysAwake {
		return reason + ", but its host can no longer sleep"
	}
	return reason
}
