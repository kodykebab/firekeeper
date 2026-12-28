package controller

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// Tailnet is the private network of the user.
type Tailnet interface {
	// Run serves the web UI with HTTPS and the API with the given TLS configuration until the context ends.
	Run(ctx context.Context, browser, api http.Handler, apiSecurity *tls.Config)
	Connect() error
	Disconnect(context.Context) error
	Status(context.Context) (*pb.Tailnet, error)
	// Machine returns the machine behind an address of the network.
	Machine(ctx context.Context, address string) (store.Machine, error)
	Dial(ctx context.Context, network, address string) (net.Conn, error)
}

type tailnetService struct{ *Controller }

func (s tailnetService) Get(ctx context.Context, _ *connect.Request[pb.TailnetServiceGetRequest]) (*connect.Response[pb.TailnetServiceGetResponse], error) {
	status, err := s.tailnet.Status(ctx)
	s.saveTailnetAddresses(status) // an invitation can follow at once
	return connect.NewResponse(&pb.TailnetServiceGetResponse{Tailnet: status}), err
}

// Connect may run twice without harm, so it needs no request record. The same holds for Disconnect.
func (s tailnetService) Connect(ctx context.Context, _ *connect.Request[pb.ConnectRequest]) (*connect.Response[pb.ConnectResponse], error) {
	before, err := s.tailnet.Status(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.tailnet.Connect(); err != nil {
		return nil, err
	}
	if before.GetState() == pb.TailnetState_TAILNET_STATE_OFF {
		err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
			return tx.AddEvent(store.Event{Kind: "tailnet.connected", Message: "connected the controller to a tailnet"})
		})
		if err != nil {
			return nil, err
		}
	}
	status, err := s.tailnet.Status(ctx)
	s.saveTailnetAddresses(status)
	return connect.NewResponse(&pb.ConnectResponse{Tailnet: status}), err
}

func (s tailnetService) Disconnect(ctx context.Context, _ *connect.Request[pb.DisconnectRequest]) (*connect.Response[pb.DisconnectResponse], error) {
	if err := s.tailnet.Disconnect(ctx); err != nil {
		return nil, err
	}
	s.saveTailnetAddresses(&pb.Tailnet{State: pb.TailnetState_TAILNET_STATE_OFF})
	return connect.NewResponse(&pb.DisconnectResponse{}), s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		// The next network can be another one, and there each machine has another ID.
		if err := tx.ForgetMachines(); err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "tailnet.disconnected", Message: "disconnected the controller from the tailnet"})
	})
}
