// Package tunnel carries one connection from a device through an agent to a workload.
//
// A tunnel is one TLS connection. The device sends its ticket, the agent answers with one
// reply, and then both sides carry plain bytes.
package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/transport"
)

const (
	protocol = "firekeeper-tunnel/1"
	// openTimeout covers the connection to the node and the handshake.
	openTimeout = 15 * time.Second
	// WakeTimeout is how long a connection waits for a workload that wakes or starts.
	WakeTimeout = 30 * time.Second
	// answerTimeout is longer, so that the reason of the node still arrives.
	answerTimeout = WakeTimeout + 5*time.Second
	// maximumMessage is far above the size of a ticket.
	maximumMessage = 4 << 10
)

// ErrRefused means that the agent did not open the tunnel.
var ErrRefused = errors.New("the node refused the connection")

type reply struct {
	// Error is empty when the tunnel is open.
	Error string `json:"error,omitempty"`
}

// Node is the agent at the other end.
type Node struct {
	Key       identity.PublicKey
	Addresses []string
	// Dial is nil for the network of this host.
	Dial transport.DialFunc
}

// Open connects a device to the workload and the port of its ticket.
func Open(ctx context.Context, key identity.Key, node Node, ticket identity.SignedTicket) (net.Conn, error) {
	return node.connect(ctx, key, protocol, ticket, answerTimeout)
}

func (n Node) connect(ctx context.Context, key identity.Key, protocol string, message any, timeout time.Duration) (net.Conn, error) {
	configuration, err := key.ClientTLS(n.Key)
	if err != nil {
		return nil, err
	}
	configuration.NextProtos = []string{protocol}
	opening, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	connection, err := transport.Dial(opening, n.Dial, n.Addresses, configuration)
	if err != nil {
		return nil, fmt.Errorf("the node does not answer: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { connection.NetConn().Close() })
	err = request(connection, message, timeout)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		connection.NetConn().Close()
		return nil, err
	}
	return connection, nil
}

func request(connection *tls.Conn, message any, timeout time.Duration) error {
	connection.SetDeadline(time.Now().Add(timeout))
	if err := send(connection, message); err != nil {
		return err
	}
	var answer reply
	if err := receive(connection, &answer); err != nil {
		return fmt.Errorf("the node ended the connection: %w", err)
	}
	if answer.Error != "" {
		return fmt.Errorf("%w: %s", ErrRefused, answer.Error)
	}
	return connection.SetDeadline(time.Time{})
}

// Join copies both directions until both ends are done, or until one side fails.
func Join(left, right io.ReadWriteCloser) {
	defer left.Close()
	defer right.Close()
	done := make(chan error, 2)
	forward := func(to, from io.ReadWriteCloser) {
		_, err := io.Copy(to, from)
		if half, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
			err = half.CloseWrite()
		} else if err == nil {
			err = io.EOF
		}
		done <- err
	}
	go forward(left, right)
	go forward(right, left)
	if err := <-done; err == nil {
		<-done
	}
}

func send(to io.Writer, message any) error {
	content, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(content) > maximumMessage {
		return errors.New("the message is too long")
	}
	_, err = to.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(content))), content...))
	return err
}

func receive(from io.Reader, message any) error {
	var length uint16
	if err := binary.Read(from, binary.BigEndian, &length); err != nil {
		return err
	}
	if length > maximumMessage {
		return errors.New("the message is too long")
	}
	content := make([]byte, length)
	if _, err := io.ReadFull(from, content); err != nil {
		return err
	}
	return json.Unmarshal(content, message)
}
