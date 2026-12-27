// Package libvirtsocket opens connections to a libvirt daemon.
package libvirtsocket

import (
	"context"
	"net"

	"github.com/digitalocean/go-libvirt"
)

// Connect opens a connection that ends with the context, because the library has no timeouts. A read
// deadline does not work, because the library repeats a read that times out.
func Connect(ctx context.Context, socketPath string) (client *libvirt.Libvirt, disconnect func(), err error) {
	socket, err := new(net.Dialer).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, nil, err
	}
	release := context.AfterFunc(ctx, func() { socket.Close() })
	client = libvirt.NewWithDialer(connection{socket})
	if err := client.ConnectToURI(libvirt.QEMUSystem); err != nil {
		release()
		socket.Close()
		return nil, nil, err
	}
	return client, func() {
		// libvirt logs an error for each client that leaves first. After this call it closes the connection.
		if ctx.Err() == nil && client.ConnectClose() == nil {
			select {
			case <-client.Disconnected():
			case <-ctx.Done():
			}
		}
		release()
		socket.Close()
		<-client.Disconnected()
	}, nil
}

type connection struct{ net.Conn }

// Dial lets the library use an open connection.
func (c connection) Dial() (net.Conn, error) { return c.Conn, nil }
