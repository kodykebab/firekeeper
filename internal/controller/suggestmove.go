package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// A node with less memory left after all limits is short of it.
	shortShare = 0.1
	// spareShare is what a move must leave on the new node, so that the next suggestion does not move the stack back.
	spareShare = 0.25
)

// nodeRoom is the memory of a node after all limits.
type nodeRoom struct {
	store.Node
	freeBytes int64
}

func (r nodeRoom) short() bool {
	return float64(r.freeBytes) < shortShare*float64(r.Information.MemoryBytes)
}

// movableStack is a stack with the limits of its workloads.
type movableStack struct {
	store.Stack
	intents     []model.Intent
	memoryBytes int64
}

// suggestMoves names one stack for each node that is short of memory, if another node has much more room.
func (c *Controller) suggestMoves(ctx context.Context, tx *store.Tx, nodes []store.Node) ([]*pb.Insight, error) {
	var rooms []nodeRoom
	for _, node := range nodes {
		if !node.Approved || !c.fleet.node(node.ID).online() || c.checkHold(node) != nil || node.Information.MemoryBytes == 0 || !callerOf(ctx).can(store.RoleViewer, node.ID, "") {
			continue
		}
		need, err := c.memoryNeed(ctx, tx, &stackPlan{node: node})
		if err != nil {
			return nil, err
		}
		if need.missingPeak || len(need.unknown) > 0 {
			continue
		}
		rooms = append(rooms, nodeRoom{node, need.freeBytes()})
	}
	slices.SortFunc(rooms, func(a, b nodeRoom) int {
		return cmp.Or(cmp.Compare(b.freeBytes, a.freeBytes), cmp.Compare(a.Name, b.Name))
	})
	var insights []*pb.Insight
	for _, from := range rooms {
		if !from.short() {
			continue
		}
		insight, err := c.suggestMove(ctx, tx, from, rooms)
		if err != nil {
			return nil, err
		}
		if insight != nil {
			insights = append(insights, insight)
		}
	}
	return insights, nil
}

// suggestMove looks for the smallest stack whose move is enough.
func (c *Controller) suggestMove(ctx context.Context, tx *store.Tx, from nodeRoom, rooms []nodeRoom) (*pb.Insight, error) {
	stacks, err := movableStacks(tx, from.ID)
	if err != nil {
		return nil, err
	}
	for _, stack := range stacks {
		after := from
		if after.freeBytes += stack.memoryBytes; after.short() {
			continue
		}
		for _, to := range rooms {
			if to.ID == from.ID || to.Sleep.After > 0 {
				continue
			}
			left, err := c.roomAfterMove(ctx, tx, stack, from.Node, to.Node)
			if errors.Is(err, store.ErrInvalid) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if float64(left) >= spareShare*float64(to.Information.MemoryBytes) {
				return &pb.Insight{
					Kind: pb.InsightKind_INSIGHT_KIND_MOVE_STACK, Node: from.Name, Stack: stack.Name,
					Text:   fmt.Sprintf("%s has only %d MiB of memory left after all limits. %s would still have %d MiB with this stack.", from.Name, max(0, from.freeBytes)/mebibyte, to.Name, left/mebibyte),
					Change: "fk move " + stack.Name + " --to " + to.Name,
				}, nil
			}
		}
	}
	return nil, nil
}

// movableStacks returns the stacks of a node, the smallest first.
func movableStacks(tx *store.Tx, nodeID string) ([]movableStack, error) {
	workloads, err := tx.NodeWorkloads(nodeID)
	if err != nil {
		return nil, err
	}
	byName := map[string]*movableStack{}
	for _, workload := range workloads {
		intent := workload.Intent
		stack := byName[intent.Stack]
		if stack == nil {
			saved, err := tx.Stack(intent.Stack)
			if err != nil {
				return nil, err
			}
			stack = &movableStack{Stack: saved}
			byName[intent.Stack] = stack
		}
		stack.intents = append(stack.intents, intent)
		if intent.Container != nil {
			stack.memoryBytes += intent.Container.MemoryBytes
		}
	}
	var stacks []movableStack
	for name, stack := range byName {
		busy, err := isBusy(tx, name)
		if err != nil {
			return nil, err
		}
		if !busy {
			stacks = append(stacks, *stack)
		}
	}
	slices.SortFunc(stacks, func(a, b movableStack) int {
		return cmp.Or(cmp.Compare(a.memoryBytes, b.memoryBytes), cmp.Compare(a.Name, b.Name))
	})
	return stacks, nil
}

// roomAfterMove returns the memory that stays free on the new node. The error is store.ErrInvalid when the stack should not go there.
func (c *Controller) roomAfterMove(ctx context.Context, tx *store.Tx, stack movableStack, from, to store.Node) (int64, error) {
	for _, intent := range stack.intents {
		if err := checkMovable(intent, from, to); err != nil {
			return 0, err
		}
	}
	if _, err := newPlaces(stack.Stack, to); err != nil {
		return 0, err
	}
	if stack.Backup != nil && len(stack.Backup.Exclude) > 0 {
		return 0, invalid("a volume of the stack would not move")
	}
	problem, err := c.diskProblem(ctx, to, stack.Stack.Placement)
	if err != nil {
		return 0, err
	}
	if problem != "" {
		return 0, invalid("%s", problem)
	}
	keeps, err := c.keepsBackups(tx, stack.Backup, to)
	if err != nil {
		return 0, err
	}
	if keeps {
		return 0, invalid("%s keeps the backups of the stack", to.Name)
	}
	plan, err := c.planMove(ctx, tx, stack.Stack, stack.intents, to)
	return plan.freeBytes, err
}
