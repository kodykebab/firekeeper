package controller

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// Tailnet is the private network of the user.
type Tailnet interface {
	// Run serves the handler with HTTPS in the network until the context ends.
	Run(context.Context, http.Handler)
	Connect() error
	Disconnect(context.Context) error
	Status(context.Context) (*pb.Tailnet, error)
}

type tailnetService struct{ *Controller }

func (s tailnetService) Get(ctx context.Context, _ *connect.Request[pb.TailnetServiceGetRequest]) (*connect.Response[pb.TailnetServiceGetResponse], error) {
	status, err := s.tailnet.Status(ctx)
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
		if err := s.tailnetEvent(ctx, "tailnet.connected", "connected the controller to a tailnet"); err != nil {
			return nil, err
		}
	}
	status, err := s.tailnet.Status(ctx)
	return connect.NewResponse(&pb.ConnectResponse{Tailnet: status}), err
}

func (s tailnetService) Disconnect(ctx context.Context, _ *connect.Request[pb.DisconnectRequest]) (*connect.Response[pb.DisconnectResponse], error) {
	if err := s.tailnet.Disconnect(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.DisconnectResponse{}), s.tailnetEvent(ctx, "tailnet.disconnected", "disconnected the controller from the tailnet")
}

func (s tailnetService) tailnetEvent(ctx context.Context, kind, message string) error {
	return s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		return tx.AddEvent(store.Event{Kind: kind, Message: message})
	})
}
