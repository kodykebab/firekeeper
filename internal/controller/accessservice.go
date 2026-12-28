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
	port, shell, role := request.Msg.GetPort(), request.Msg.GetShell(), store.RoleOperator
	switch {
	case shell && port != 0:
		return nil, invalid("a shell has no port")
	case shell && !s.configuration.Shell:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the shell is off in this cluster. Set shell: true in controller.yaml and restart the controller"))
	case shell:
		role = store.RoleAdmin
	case port == 0 || port > math.MaxUint16:
		return nil, invalid("the port must be from 1 to 65535")
	}
	var workload store.Workload
	var node store.Node
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		workload, node, err = s.workload(ctx, tx, request.Msg.GetWorkloadId(), role)
		return err
	})
	if err != nil {
		return nil, err
	}
	intent := workload.Intent
	switch {
	case intent.Desired == model.DesiredRemoved:
		return nil, invalid("%s/%s is being removed", intent.Stack, intent.Name)
	case shell && intent.IsVM():
		return nil, invalid("%s/%s is a VM. Use fk ssh", intent.Stack, intent.Name)
	case len(node.Information.Addresses) == 0:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the node "+node.Name+" has no address for tunnels. See the log of its agent"))
	}
	if shell {
		// Without this entry there is no shell. The command stays out of it, because it can hold a secret.
		err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
			return tx.AddEvent(store.Event{Kind: "workload.shell", Node: node.Name, Stack: intent.Stack, Workload: intent.Name, Message: "a shell in the container was opened"})
		})
		if err != nil {
			return nil, err
		}
		s.fleet.ring()
	}
	ticket, err := s.key.SignTicket(identity.Ticket{
		Device: peerKey(ctx), WorkloadID: intent.WorkloadID, Port: uint16(port), Shell: shell, ExpiresAt: time.Now().Add(identity.TicketLifetime),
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
	role := store.RoleOperator
	if tunnel.GetShell() {
		if !s.configuration.Shell {
			return false, nil
		}
		role = store.RoleAdmin
	}
	workload, err := tx.Workload(tunnel.GetWorkloadId())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && caller{device}.can(role, workload.NodeID, workload.Intent.Stack), err
}
