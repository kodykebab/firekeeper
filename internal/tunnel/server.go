package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/identity"
)

// maximumTunnels limits all connections of a server, also those without a ticket yet.
const maximumTunnels = 128

// Session is one open tunnel.
type Session struct {
	ID         string
	Device     identity.PublicKey
	WorkloadID string
}

// Server opens tunnels for devices with a ticket.
type Server struct {
	// controller returns the key that signs the tickets now.
	controller func() (identity.PublicKey, error)
	security   *tls.Config
	log        *slog.Logger
	// dial connects to a port of a managed workload, and to nothing else.
	dial func(ctx context.Context, workloadID string, port uint16) (net.Conn, error)
	// moved takes the new addresses of the controller.
	moved func(context.Context, Move) error
	// registry returns the images for another node, or why it may not have them.
	registry func(node identity.PublicKey) (http.Handler, error)
	slots    chan struct{}

	mutex sync.Mutex
	open  map[string]openTunnel
}

type openTunnel struct {
	Session
	close context.CancelFunc
}

// NewServer returns a server that trusts one controller.
func NewServer(key identity.Key, controller func() (identity.PublicKey, error), log *slog.Logger,
	dial func(context.Context, string, uint16) (net.Conn, error), moved func(context.Context, Move) error,
	registry func(identity.PublicKey) (http.Handler, error),
) (*Server, error) {
	security, err := key.ServerTLS()
	if err != nil {
		return nil, err
	}
	security.NextProtos = []string{protocol, moveProtocol, registryProtocol}
	return &Server{
		controller: controller, security: security, log: log, dial: dial, moved: moved, registry: registry,
		slots: make(chan struct{}, maximumTunnels), open: map[string]openTunnel{},
	}, nil
}

// Serve accepts connections until the listener closes. The end of the context closes all tunnels.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	for {
		socket, err := listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return err
		}
		if err != nil {
			// The host can run out of file handles for a moment.
			s.log.Warn("cannot accept a connection", "error", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		select {
		case s.slots <- struct{}{}:
			go func() {
				defer func() { <-s.slots }()
				s.handle(ctx, socket)
			}()
		default:
			s.log.Warn("too many tunnels are open", "limit", maximumTunnels)
			socket.Close()
		}
	}
}

// Sessions returns the open tunnels.
func (s *Server) Sessions() []Session {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var sessions []Session
	for _, tunnel := range s.open {
		sessions = append(sessions, tunnel.Session)
	}
	return sessions
}

// Close ends one tunnel, if it is still open.
func (s *Server) Close(id string) {
	s.mutex.Lock()
	tunnel, found := s.open[id]
	s.mutex.Unlock()
	if found {
		tunnel.close()
	}
}

func (s *Server) handle(ctx context.Context, socket net.Conn) {
	// Closing the socket ends every read and write of the tunnel at once.
	defer socket.Close()
	defer context.AfterFunc(ctx, func() { socket.Close() })()
	connection := tls.Server(socket, s.security)
	socket.SetDeadline(time.Now().Add(openTimeout))
	session, workload, err := s.accept(ctx, connection)
	if err != nil {
		s.log.Warn("refused a connection", "from", socket.RemoteAddr().String(), "error", err)
		return
	}
	if workload == nil {
		return // the controller moved, or a node ended its use of the registry
	}
	socket.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// After a half close, only the end of the workload side unblocks the last copy.
	defer context.AfterFunc(ctx, func() { socket.Close(); workload.Close() })()

	s.mutex.Lock()
	s.open[session.ID] = openTunnel{session, cancel}
	s.mutex.Unlock()
	defer func() {
		s.mutex.Lock()
		delete(s.open, session.ID)
		s.mutex.Unlock()
	}()
	log := s.log.With("device", session.Device.Fingerprint(), "workload", session.WorkloadID)
	log.Info("a tunnel is open")
	Join(connection, workload)
	log.Info("a tunnel ended")
}

// accept checks the ticket and connects to the workload. It tells the device about a refusal.
func (s *Server) accept(ctx context.Context, connection *tls.Conn) (Session, net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	if err := connection.HandshakeContext(ctx); err != nil {
		return Session{}, nil, err
	}
	device, err := identity.PeerKey(connection.ConnectionState())
	if err != nil {
		return Session{}, nil, err
	}
	switch connection.ConnectionState().NegotiatedProtocol {
	case moveProtocol:
		return Session{}, nil, s.acceptMove(ctx, connection, device)
	case registryProtocol:
		return Session{}, nil, s.serveRegistry(connection, device)
	}
	var signed identity.SignedTicket
	if err := receive(connection, &signed); err != nil {
		return Session{}, nil, err
	}
	session, workload, err := s.connect(ctx, signed, device)
	if err != nil {
		return Session{}, nil, errors.Join(err, send(connection, reply{Error: err.Error()}))
	}
	if err := send(connection, reply{}); err != nil {
		workload.Close()
		return Session{}, nil, err
	}
	return session, workload, nil
}

func (s *Server) connect(ctx context.Context, signed identity.SignedTicket, device identity.PublicKey) (Session, net.Conn, error) {
	controller, err := s.controller()
	if err != nil {
		return Session{}, nil, err
	}
	ticket, err := signed.Open(controller, device, time.Now())
	if err != nil {
		return Session{}, nil, err
	}
	workload, err := s.dial(ctx, ticket.WorkloadID, ticket.Port)
	return Session{ID: uuid.NewString(), Device: device, WorkloadID: ticket.WorkloadID}, workload, err
}
