package controller

import (
	"context"
	"errors"
	"math"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
)

type accessService struct{ *Controller }

// CreateTicket lets the calling device open a tunnel. The traffic never passes the controller.
func (s accessService) CreateTicket(ctx context.Context, request *connect.Request[pb.CreateTicketRequest]) (*connect.Response[pb.CreateTicketResponse], error) {
	port := request.Msg.GetPort()
	if port == 0 || port > math.MaxUint16 {
		return nil, invalid("the port must be from 1 to 65535")
	}
	var workload store.Workload
	var node store.Node
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		workload, node, err = s.workload(ctx, tx, request.Msg.GetWorkloadId(), store.RoleOperator)
		return err
	})
	if err != nil {
		return nil, err
	}
	if workload.Intent.Desired == model.DesiredRemoved {
		return nil, invalid("%s/%s is being removed", workload.Intent.Stack, workload.Intent.Name)
	}
	if len(node.Information.Addresses) == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the node "+node.Name+" has no address for tunnels. See the log of its agent"))
	}
	ticket, err := s.key.SignTicket(identity.Ticket{
		Device: peerKey(ctx), WorkloadID: workload.Intent.WorkloadID, Port: uint16(port), ExpiresAt: time.Now().Add(identity.TicketLifetime),
	})
	return connect.NewResponse(&pb.CreateTicketResponse{
		AgentAddresses: node.Information.Addresses, AgentPublicKey: node.Key, Ticket: ticket.Content, Signature: ticket.Signature,
	}), err
}

// closeTunnels ends the tunnels of devices that could not get their ticket again.
func (s *agentSession) closeTunnels(ctx context.Context, tunnels []*pb.Tunnel) error {
	if len(tunnels) == 0 {
		return nil
	}
	var lost []string
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		for _, tunnel := range tunnels {
			allowed, err := s.mayStay(tx, tunnel)
			if err != nil {
				return err
			}
			if !allowed {
				lost = append(lost, tunnel.GetId())
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range lost {
		if err := s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_CloseTunnel{CloseTunnel: &pb.CloseTunnel{TunnelId: id}}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *agentSession) mayStay(tx *store.Tx, tunnel *pb.Tunnel) (bool, error) {
	device, err := tx.DeviceByKey(tunnel.GetDeviceKey())
	if errors.Is(err, store.ErrNotFound) || err == nil && !device.Approved {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	workload, err := tx.Workload(tunnel.GetWorkloadId())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && caller{device}.can(store.RoleOperator, workload.NodeID, workload.Intent.Stack), err
}
