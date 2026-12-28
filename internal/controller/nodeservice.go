package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	maximumBuildTime  = 24 * time.Hour
	minimumBuildBytes = 64 << 20
)

type nodeService struct {
	pbconnect.UnimplementedNodeServiceHandler
	*Controller
}

// inviteToken returns the token of a request. The same request always gets the same token, so
// the saved reply does not contain it.
func (c *Controller) inviteToken(ctx context.Context, request changeRequest) (identity.Token, string, error) {
	token, err := identity.NewToken(c.addresses(), c.key.Public())
	if err != nil {
		return token, "", err
	}
	token.Secret = c.secrets.derive("invitation", []byte(callerOf(ctx).ID+"\x00"+request.GetChange().GetRequestId()))[:16]
	text, err := token.Encode()
	return token, text, err
}

func (s nodeService) Invite(ctx context.Context, request *connect.Request[pb.NodeServiceInviteRequest]) (*connect.Response[pb.NodeServiceInviteResponse], error) {
	token, text, err := s.inviteToken(ctx, request.Msg)
	if err != nil {
		return nil, err
	}
	response := &pb.NodeServiceInviteResponse{}
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		expiresAt := time.Now().Add(identity.TokenLifetime)
		response.ExpiresAt = wire.FromTime(expiresAt)
		err := tx.SaveInvite(store.Invite{
			SecretHash: identity.SecretHash(token.Secret), Kind: store.InviteNode, Name: request.Msg.GetName(),
			NeedsApproval: !request.Msg.GetWithoutApproval(), ExpiresAt: expiresAt,
		})
		if err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.invited", Node: request.Msg.GetName(), Message: "an invitation for a node was created"})
	})
	response.Token = text
	return connect.NewResponse(response), err
}

func (s nodeService) Approve(ctx context.Context, request *connect.Request[pb.NodeServiceApproveRequest]) (*connect.Response[pb.NodeServiceApproveResponse], error) {
	response := &pb.NodeServiceApproveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		node, err := tx.Node(request.Msg.GetId())
		if err != nil {
			return nil, err
		}
		if err := tx.ApproveNode(node.ID, request.Msg.GetFingerprint()); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.approved", Node: node.Name, Message: "the node may connect"})
	})
	return connect.NewResponse(response), err
}

func (s nodeService) Remove(ctx context.Context, request *connect.Request[pb.NodeServiceRemoveRequest]) (*connect.Response[pb.NodeServiceRemoveResponse], error) {
	response := &pb.NodeServiceRemoveResponse{}
	var node store.Node
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) (nodeIDs []string, err error) {
		if node, err = tx.Node(request.Msg.GetId()); err != nil {
			return nil, err
		}
		if err := s.checkLostStacks(tx, node, request.Msg.GetStacks()); err != nil {
			return nil, err
		}
		targets, err := s.backupTargets(tx)
		if err != nil {
			return nil, err
		}
		for name, target := range targets {
			if target.Directory != nil && target.Directory.NodeID == node.ID {
				return nil, invalid("the backup target %s is a directory of the node %s. Move the target to another place first: fk backup target set", name, node.Name)
			}
		}
		moves, err := tx.Moves()
		if err != nil {
			return nil, err
		}
		for _, move := range moves {
			if move.To == node.ID && !move.Finished() {
				return nil, invalid("the stack %s is moving to the node %s", move.Stack, node.Name)
			}
		}
		if err := tx.RemoveNode(node.ID); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.removed", Node: node.Name, Message: "the node may no longer connect"})
	})
	if err == nil {
		s.fleet.disconnect(node.ID)
		s.fleet.allIntentsChanged() // the node must no longer get images
	}
	return connect.NewResponse(response), err
}

// checkLostStacks refuses to forget stacks that the caller did not name, or that can still run.
func (s nodeService) checkLostStacks(tx *store.Tx, node store.Node, known int32) error {
	workloads, err := tx.NodeWorkloads(node.ID)
	if err != nil {
		return err
	}
	stacks := map[string]bool{}
	for _, workload := range workloads {
		stacks[workload.Intent.Stack] = true
	}
	if len(stacks) != int(known) {
		return invalid("the node %s has %d stacks. Remove them first, or declare the node lost", node.Name, len(stacks))
	}
	if state := s.fleet.node(node.ID); known > 0 && state.heard && state.heartbeatAge <= unreachableAge {
		return invalid("the node %s was connected in the last minute, so it is not lost. Remove its stacks with fk rm", node.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(stacks)) {
		if err := tx.AddEvent(store.Event{Kind: "stack.lost", Severity: store.SeverityWarning, Node: node.Name, Stack: name, Message: "forgotten together with its lost node"}); err != nil {
			return err
		}
	}
	return nil
}

func (s nodeService) Get(ctx context.Context, request *connect.Request[pb.NodeServiceGetRequest]) (*connect.Response[pb.NodeServiceGetResponse], error) {
	response := &pb.NodeServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		node, err := tx.Node(request.Msg.GetId())
		if err != nil {
			return err
		}
		if err := callerOf(ctx).require(store.RoleViewer, node.ID, ""); err != nil {
			return err
		}
		response.Node, err = s.nodeView(tx, node)
		return err
	})
	return connect.NewResponse(response), err
}

func (s nodeService) List(ctx context.Context, _ *connect.Request[pb.NodeServiceListRequest]) (*connect.Response[pb.NodeServiceListResponse], error) {
	response := &pb.NodeServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if !callerOf(ctx).can(store.RoleViewer, node.ID, "") {
				continue
			}
			view, err := s.nodeView(tx, node)
			if err != nil {
				return err
			}
			response.Nodes = append(response.Nodes, view)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func (s nodeService) SetBuildLimits(ctx context.Context, request *connect.Request[pb.SetBuildLimitsRequest]) (*connect.Response[pb.SetBuildLimitsResponse], error) {
	response := &pb.SetBuildLimitsResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		node, err := tx.Node(request.Msg.GetId())
		if err != nil {
			return nil, err
		}
		limits, memory := node.BuildLimits, node.Information.MemoryBytes
		if request.Msg.Time != nil {
			limits.Time = request.Msg.GetTime().AsDuration()
		}
		if request.Msg.MemoryBytes != nil {
			limits.MemoryBytes = request.Msg.GetMemoryBytes()
		}
		switch {
		case limits.Time != 0 && (limits.Time < time.Second || limits.Time > maximumBuildTime):
			return nil, invalid("the time of a build must be between 1 second and %s", maximumBuildTime)
		case limits.MemoryBytes != 0 && limits.MemoryBytes < minimumBuildBytes:
			return nil, invalid("a build needs at least %d MiB of memory", minimumBuildBytes>>20)
		case memory != 0 && limits.MemoryBytes > memory:
			return nil, invalid("the node %s has only %d MiB of memory", node.Name, memory>>20)
		}
		if err := tx.SaveBuildLimits(node.ID, limits); err != nil {
			return nil, err
		}
		limits = limits.OrDefault(memory)
		return nil, tx.AddEvent(store.Event{
			Kind: "node.build_limits", Node: node.Name, Message: fmt.Sprintf("a build may take %s and use %d MiB", limits.Time, limits.MemoryBytes>>20),
		})
	})
	return connect.NewResponse(response), err
}

// SetHold asks the agent to change its maintenance hold and waits until a report confirms it.
// A repeat has no extra effect, so no request record is needed.
func (s nodeService) SetHold(ctx context.Context, request *connect.Request[pb.SetHoldRequest]) (*connect.Response[pb.SetHoldResponse], error) {
	var node store.Node
	if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		node, err = tx.Node(request.Msg.GetId())
		return err
	}); err != nil {
		return nil, err
	}
	hold := request.Msg.GetHold()
	message := &pb.SessionResponse{Message: &pb.SessionResponse_SetMaintenance{SetMaintenance: &pb.SetMaintenance{Hold: hold}}}
	err := s.fleet.request(ctx, node.ID, message, func() bool {
		return slices.Contains(s.fleet.node(node.ID).reasons, string(model.ReasonMaintenance)) == hold
	})
	if errors.Is(err, errNotConnected) {
		err = fmt.Errorf("%w. On the host, run: firekeeper-agent hold", err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	event := "the maintenance hold ended"
	if hold {
		event = "the maintenance hold started, the agent only observes"
	}
	err = s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		return tx.AddEvent(store.Event{Kind: "node.hold", Node: node.Name, Message: event})
	})
	return connect.NewResponse(&pb.SetHoldResponse{}), err
}
