package agent

import (
	"context"
	"log/slog"
	"net"
	"slices"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

// access listens for devices that have a ticket.
type access struct {
	*tunnel.Server
	// wanted returns the addresses from the configuration. The address of the LAN can change.
	wanted func() ([]string, error)
	// serve handles the tunnels of a listener. They outlive a session with the controller.
	serve     func(net.Listener)
	log       *slog.Logger
	listeners map[string]net.Listener
}

// listen opens the missing listeners and returns the open ones. It runs before each session,
// so a problem with an address never stops the agent.
func (a *access) listen(ctx context.Context) []string {
	wanted, err := a.wanted()
	if err != nil {
		a.log.Error("devices cannot reach this node", "error", err)
		return nil
	}
	for address, listener := range a.listeners {
		if !slices.Contains(wanted, address) {
			listener.Close()
			delete(a.listeners, address)
		}
	}
	var open []string
	for _, address := range wanted {
		if a.listeners[address] == nil {
			listener, err := transport.Listen(ctx, address)
			if err != nil {
				a.log.Error("devices cannot reach this node", "error", err)
				continue
			}
			a.listeners[address] = listener
			go a.serve(listener)
		}
		open = append(open, a.listeners[address].Addr().String())
	}
	return open
}

func (a *access) close() {
	for _, listener := range a.listeners {
		listener.Close()
	}
}

// report lists the open tunnels, so the controller can check the rights of their devices.
func (a *access) report() []*pb.Tunnel {
	var tunnels []*pb.Tunnel
	for _, session := range a.Sessions() {
		tunnels = append(tunnels, &pb.Tunnel{Id: session.ID, DeviceKey: session.Device, WorkloadId: session.WorkloadID, Shell: session.Shell})
	}
	return tunnels
}
