package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
)

const registryProtocol = "firekeeper-registry/1"

// OpenRegistry connects a node to the node that keeps the images. The connection carries HTTP.
func OpenRegistry(ctx context.Context, key identity.Key, node Node) (net.Conn, error) {
	return node.connect(ctx, key, registryProtocol, struct{}{}, openTimeout)
}

func (s *Server) serveRegistry(connection *tls.Conn, node identity.PublicKey) error {
	if err := receive(connection, &struct{}{}); err != nil {
		return err
	}
	return serveHTTP(connection, func() (http.Handler, error) { return s.Registry(node) })
}

// serveHTTP answers the requests of one connection, or tells the other side why it may not send any.
func serveHTTP(connection *tls.Conn, open func() (http.Handler, error)) error {
	handler, err := open()
	if err != nil {
		return errors.Join(err, send(connection, reply{Error: err.Error()}))
	}
	if err := send(connection, reply{}); err != nil {
		return err
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return err
	}
	server := http.Server{Handler: handler, ReadHeaderTimeout: openTimeout, IdleTimeout: 2 * time.Minute}
	if err := server.Serve(listenOnce(connection)); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// onceListener returns one connection, and then waits until it closes.
type onceListener struct {
	net.Conn
	accepted chan net.Conn
}

func listenOnce(connection net.Conn) onceListener {
	listener := onceListener{connection, make(chan net.Conn, 1)}
	listener.accepted <- closeNotifier{connection, sync.OnceFunc(func() { close(listener.accepted) })}
	return listener
}

func (l onceListener) Accept() (net.Conn, error) {
	if connection, open := <-l.accepted; open {
		return connection, nil
	}
	return nil, net.ErrClosed
}

func (l onceListener) Addr() net.Addr { return l.LocalAddr() }

type closeNotifier struct {
	net.Conn
	closed func()
}

func (c closeNotifier) Close() error {
	c.closed()
	return c.Conn.Close()
}
