package controller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// defaultReplaceDelay leaves time for a reboot and an update of a host.
const defaultReplaceDelay = 5 * time.Minute

func (c Configuration) replaceDelay() time.Duration {
	if c.ReplaceDelay == 0 {
		return defaultReplaceDelay
	}
	return c.ReplaceDelay
}

// replacer starts the stacks of a lost node on another one, when their manifest allows two copies. Only one loop uses it.
type replacer struct {
	*Controller
	startedAt time.Time
	// problems says why a stack got no new node, so that each reason makes one event.
	problems map[string]string
}

func (r *replacer) run(ctx context.Context) error {
	var lost []string
	err := r.store.Read(ctx, func(tx *store.Tx) error {
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		for _, name := range names {
			stack, err := tx.Stack(name)
			if err != nil {
				return err
			}
			if !stack.ReplaceOnUnreachable {
				continue
			}
			node, err := tx.Node(stack.NodeID)
			if err != nil {
				return err
			}
			if r.isLost(node) {
				lost = append(lost, name)
			} else {
				delete(r.problems, name)
			}
		}
		return nil
	})
	problems := []error{err}
	for _, name := range lost {
		replaced, problem := false, ""
		err := r.store.Write(ctx, actorController, func(tx *store.Tx) (err error) {
			replaced, err = r.replace(ctx, tx, name)
			if !errors.Is(err, store.ErrInvalid) {
				return err
			}
			if problem = textOf(err); problem == r.problems[name] {
				return nil
			}
			return tx.AddEvent(store.Event{Kind: "stack.not-replaced", Severity: store.SeverityError, Stack: name, Message: problem})
		})
		if err == nil {
			r.problems[name] = problem
		}
		if err == nil && replaced {
			r.fleet.allIntentsChanged()
			r.fleet.ring()
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// isLost reports whether a node is silent for a long time without a known reason, such as sleep or maintenance.
func (r *replacer) isLost(node store.Node) bool {
	live := r.fleet.node(node.ID)
	silence := live.heartbeatAge
	if !live.heard {
		silence = time.Since(r.startedAt)
	}
	return node.Approved && live.isGone() && !live.inMaintenance() && silence > r.configuration.replaceDelay() && r.checkHold(node) == nil
}

// replace gives the stack to another node. The lost node deletes its containers when it is back.
func (r *replacer) replace(ctx context.Context, tx *store.Tx, name string) (bool, error) {
	stack, err := tx.Stack(name)
	if err != nil {
		return false, err
	}
	from, err := tx.Node(stack.NodeID)
	if err != nil {
		return false, err
	}
	workloads, err := tx.Workloads(name)
	if err != nil {
		return false, err
	}
	busy, err := isBusy(tx, name)
	if err != nil {
		return false, err
	}
	runs := slices.ContainsFunc(workloads, func(workload store.Workload) bool { return workload.Intent.Desired == model.DesiredRunning })
	if !stack.ReplaceOnUnreachable || !r.isLost(from) || busy || !runs {
		return false, nil
	}
	move := store.Move{Stack: name}
	var present []model.Intent
	for _, workload := range workloads {
		workload.Intent.ForceStop, workload.Intent.ResolveOperation = false, ""
		move.Workloads = append(move.Workloads, workload.Intent)
		if workload.Intent.Desired != model.DesiredRemoved {
			present = append(present, workload.Intent)
		}
	}
	to, err := r.newNode(ctx, tx, stack, from, present)
	if err != nil {
		return false, err
	}
	if err := deleteContainers(tx, name); err != nil {
		return false, err
	}
	if err := tx.KeepOldCopies(name); err != nil {
		return false, err
	}
	if err := placeStack(tx, &move, stack, to.ID, nil); err != nil {
		return false, err
	}
	return true, tx.AddEvent(store.Event{
		Kind: "stack.replaced", Severity: store.SeverityWarning, Node: to.Name, Stack: name,
		Message: "the node " + from.Name + " does not answer, so the stack runs on " + to.Name + " now",
	})
}

// isBusy reports whether an update, a move or a conversion of the stack is open.
func isBusy(tx *store.Tx, name string) (bool, error) {
	open, err := hasProcedure(tx, name)
	if err != nil || open {
		return open, err
	}
	return isUpdating(tx, name)
}

// newNode returns the best node for the workloads of a lost one.
func (r *replacer) newNode(ctx context.Context, tx *store.Tx, stack store.Stack, from store.Node, workloads []model.Intent) (store.Node, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return store.Node{}, err
	}
	built := slices.ContainsFunc(workloads, func(intent model.Intent) bool { return intent.Container.Build != nil })
	if keeper := imageKeeper(nodes); built && keeper != nil && !r.fleet.node(keeper.ID).online() {
		return store.Node{}, invalid("the node %s does not answer, and the image of the stack is on %s, which is not online", from.Name, keeper.Name)
	}
	var best *candidate
	var problems []string
	for _, node := range nodes {
		if node.ID == from.ID {
			continue
		}
		plan, err := r.tryReplacement(ctx, tx, stack, from, node, workloads)
		if errors.Is(err, store.ErrInvalid) {
			problems = append(problems, node.Name+": "+textOf(err))
			continue
		}
		if err != nil {
			return store.Node{}, err
		}
		option := candidate{plan: plan, staysAwake: node.Sleep.After == 0 || !slices.ContainsFunc(workloads, needsAwakeHost)}
		if err := r.rank(ctx, tx, &option); err != nil {
			return store.Node{}, err
		}
		if option.diskProblem, err = r.diskProblem(ctx, node, plan.rules); err != nil {
			return store.Node{}, err
		}
		if best == nil || option.compare(*best) < 0 {
			best = &option
		}
	}
	if best == nil {
		return store.Node{}, invalid("the node %s does not answer, and no other node can run the stack. %s", from.Name, strings.Join(problems, ". "))
	}
	return best.plan.node, nil
}

func (r *replacer) tryReplacement(ctx context.Context, tx *store.Tx, stack store.Stack, from, to store.Node, workloads []model.Intent) (stackPlan, error) {
	live := r.fleet.node(to.ID)
	switch {
	case !to.Approved || !live.online():
		return stackPlan{}, invalid("it is not online")
	case live.connectedFor < r.configuration.replaceDelay():
		// After a failure of the network, the lost node can come back a few seconds after this one.
		return stackPlan{}, invalid("it was offline a short time ago")
	case r.checkHold(to) != nil || live.inMaintenance():
		return stackPlan{}, invalid("it has a hold")
	}
	for _, intent := range workloads {
		if err := checkMovable(intent, from, to); err != nil {
			return stackPlan{}, err
		}
	}
	return r.planMove(ctx, tx, stack, workloads, to)
}

func (s nodeState) inMaintenance() bool {
	return slices.Contains(s.reasons, string(model.ReasonMaintenance))
}

// isGone reports whether the node has no session, although it did not announce sleep.
func (s nodeState) isGone() bool {
	return !slices.Contains([]pb.Connectivity{pb.Connectivity_CONNECTIVITY_ONLINE, pb.Connectivity_CONNECTIVITY_RECOVERING, pb.Connectivity_CONNECTIVITY_SLEEPING}, s.connectivity)
}
