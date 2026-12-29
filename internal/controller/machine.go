package controller

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/transport"
)

const tailnetInterval = 5 * time.Second

// tailnetPeer is the address in the tailnet from which a call comes.
type tailnetPeer struct{}

func fromTailnet(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		next.ServeHTTP(writer, request.WithContext(context.WithValue(request.Context(), tailnetPeer{}, request.RemoteAddr)))
	})
}

// checkMachine refuses a node that calls from another machine of the tailnet than before, because somebody may have
// copied its key. An admin approves the new machine.
func (c *Controller) checkMachine(ctx context.Context, node store.Node) error {
	address, ok := ctx.Value(tailnetPeer{}).(string)
	if !ok {
		return nil
	}
	machine, err := c.tailnet.Machine(ctx, address)
	if err != nil {
		c.log.Error("cannot look up a machine of the tailnet", "node", node.Name, "error", err)
		return connect.NewError(connect.CodeUnavailable, errors.New("the controller cannot check the Tailscale machine of this node"))
	}
	if machine.ID == node.Machine.ID {
		return nil
	}
	if node.Machine.ID != "" && machine.ID == node.RefusedMachine.ID {
		return errMachine
	}
	event := store.Event{Kind: "node.machine", Node: node.Name, Message: "the node connects from the Tailscale machine " + machine.Name}
	if node.Machine.ID != "" {
		err = errMachine
		event = store.Event{Kind: "node.refused", Node: node.Name, Severity: store.SeverityError,
			Message: "the node now connects from the Tailscale machine " + machine.Name + " instead of " + node.Machine.Name + ". Approve the node again if this is right"}
	}
	saved := c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if err := tx.SaveMachine(node.ID, machine); err != nil {
			return err
		}
		return tx.AddEvent(event)
	})
	c.fleet.ring()
	return errors.Join(saved, err)
}

var errMachine = connect.NewError(connect.CodePermissionDenied, errors.New("this node connects from another Tailscale machine than before. An admin must approve it again"))

// watchTailnet keeps the addresses in the tailnet, so that nodes and devices learn them.
func (c *Controller) watchTailnet(ctx context.Context) {
	for {
		status, err := c.tailnet.Status(ctx)
		if err == nil {
			c.saveTailnetAddresses(status)
		} else if ctx.Err() == nil {
			c.log.Error("cannot read the state of the tailnet", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(tailnetInterval):
		}
	}
}

func (c *Controller) saveTailnetAddresses(status *pb.Tailnet) {
	addresses := status.GetApiAddresses()
	if len(addresses) == 0 && status.GetState() != pb.TailnetState_TAILNET_STATE_OFF {
		return // it starts, so the old addresses can still be right
	}
	if address, _ := c.netBirdAddress.Load().(string); address != "" && !slices.Contains(c.configuration.Listen, address) {
		addresses = append(slices.Clone(addresses), address)
	}
	before := c.tailnetAddresses.Swap(&addresses)
	if before == nil || !slices.Equal(*before, addresses) {
		c.fleet.allIntentsChanged()
	}
}

// dial reaches a node. The host of the controller needs no Tailscale of its own.
func (c *Controller) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if parsed, err := netip.ParseAddrPort(address); err == nil && transport.InTailnet(parsed.Addr()) && !transport.NetBird().Contains(parsed.Addr()) {
		return c.tailnet.Dial(ctx, network, address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}
