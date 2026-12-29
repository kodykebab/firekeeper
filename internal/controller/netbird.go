package controller

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/kodykebab/firekeeper/internal/transport"
)

const netBirdInterval = 5 * time.Second

// serveNetBird also listens in the NetBird network of this host, while it is in one. NetBird can start after the controller.
func (c *Controller) serveNetBird(ctx context.Context, server *http.Server) {
	_, port, err := net.SplitHostPort(c.configuration.Listen[0])
	if err != nil {
		c.log.Error("the port for NetBird is not known", "error", err)
		return
	}
	var listener net.Listener
	present := ""
	for {
		wanted := ""
		if network := transport.NetBird(); network.IsValid() {
			wanted = net.JoinHostPort(network.Addr().String(), port)
		}
		if wanted != present && listener != nil {
			listener.Close()
			listener, present = nil, ""
			c.netBirdAddress.Store("")
		}
		if wanted != present {
			if listener, err = transport.Listen(ctx, wanted); err != nil {
				c.log.Error("nothing can reach the controller through NetBird", "error", err)
			} else {
				present = wanted
				c.netBirdAddress.Store(wanted)
				c.log.Info("listening", "address", wanted)
				go c.serveUntilClosed(server, listener)
			}
		}
		select {
		case <-ctx.Done():
			return // the end of the server closes the listener
		case <-time.After(netBirdInterval):
		}
	}
}

func (c *Controller) serveUntilClosed(server *http.Server, listener net.Listener) {
	if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		c.log.Error("nothing can reach the controller through NetBird", "error", err)
	}
}
