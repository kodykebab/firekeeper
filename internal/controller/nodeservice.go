package controller

import (
	"context"
	"errors"
	"fmt"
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

// holdTimeout leaves the caller time to get the reply.
const holdTimeout = 10 * time.Second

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
		if err := tx.RemoveNode(node.ID); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.removed", Node: node.Name, Message: "the node may no longer connect"})
	})
	if err == nil {
		s.fleet.disconnect(node.ID)
	}
	return connect.NewResponse(response), err
}

func (s nodeService) Get(ctx context.Context, request *connect.Request[pb.NodeServiceGetRequest]) (*connect.Response[pb.NodeServiceGetResponse], error) {
	response := &pb.NodeServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		node, err := tx.Node(request.Msg.GetId())
		if err != nil {
			return err
		}
		response.Node = s.nodeView(node)
		return callerOf(ctx).require(store.RoleViewer, node.ID, "")
	})
	return connect.NewResponse(response), err
}

func (s nodeService) List(ctx context.Context, _ *connect.Request[pb.NodeServiceListRequest]) (*connect.Response[pb.NodeServiceListResponse], error) {
	response := &pb.NodeServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		nodes, err := tx.Nodes()
		for _, node := range nodes {
			if callerOf(ctx).can(store.RoleViewer, node.ID, "") {
				response.Nodes = append(response.Nodes, s.nodeView(node))
			}
		}
		return err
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
	err := s.fleet.send(node.ID, &pb.SessionResponse{Message: &pb.SessionResponse_SetMaintenance{SetMaintenance: &pb.SetMaintenance{Hold: hold}}})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%w. On the host, run: firekeeper-agent hold", err))
	}
	ctx, cancel := context.WithTimeout(ctx, holdTimeout)
	defer cancel()
	for {
		changed := s.fleet.changed()
		if slices.Contains(s.fleet.node(node.ID).reasons, string(model.ReasonMaintenance)) == hold {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("the agent did not confirm the change"))
		}
	}
	message := "the maintenance hold ended"
	if hold {
		message = "the maintenance hold started, the agent only observes"
	}
	err = s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		return tx.AddEvent(store.Event{Kind: "node.hold", Node: node.Name, Message: message})
	})
	return connect.NewResponse(&pb.SetHoldResponse{}), err
}
