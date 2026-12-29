package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// maximumTunnels limits all connections of a server, also those without a ticket yet.
const maximumTunnels = 256

// Handlers are the parts of an agent that a connection can reach.
type Handlers struct {
	// Controller returns the key that signs the tickets now.
	Controller func() (identity.PublicKey, error)
	// Dial connects to a port of a managed workload, and to nothing else.
	Dial func(ctx context.Context, workloadID string, port uint16) (net.Conn, error)
	// Moved takes the new addresses of the controller.
	Moved func(context.Context, Move) error
	// Registry returns the images for another node, or why it may not have them.
	Registry func(node identity.PublicKey) (http.Handler, error)
	// Backup returns a backup repository for another node, or why it may not have it.
	Backup func(node identity.PublicKey, repository string) (http.Handler, error)
	// Route connects the router to the port of a route, or says why it may not.
	Route func(ctx context.Context, router identity.PublicKey, workloadID string) (net.Conn, error)
	// Link connects a stack of another node to a port, or says why it may not.
	Link func(ctx context.Context, node identity.PublicKey, workloadID string, port uint16) (net.Conn, error)
	// Awake wakes a managed container and keeps it awake until done runs.
	Awake func(ctx context.Context, workloadID string) (containerID string, done func(), err error)
	// Exec runs a command in that container and never on the host. The end of the context ends the command.
	Exec func(ctx context.Context, containerID string, request runtime.ExecRequest) (exitCode int, err error)
}

// Session is one open tunnel or shell.
type Session struct {
	ID         string
	Device     identity.PublicKey
	WorkloadID string
	Shell      bool
}

// Server opens tunnels for devices with a ticket.
type Server struct {
	Handlers
	security *tls.Config
	log      *slog.Logger
	slots    chan struct{}

	mutex sync.Mutex
	open  map[string]openTunnel
	// used holds the signatures of the tickets that opened a shell, until they are too old.
	used map[string]time.Time
}

type openTunnel struct {
	Session
	close context.CancelFunc
}

// NewServer returns a server that trusts one controller.
func NewServer(key identity.Key, log *slog.Logger, handlers Handlers) (*Server, error) {
	security, err := key.ServerTLS()
	if err != nil {
		return nil, err
	}
	security.NextProtos = []string{protocol, moveProtocol, registryProtocol, backupProtocol, routeProtocol, linkProtocol, shellProtocol}
	return &Server{
		Handlers: handlers, security: security, log: log,
		slots: make(chan struct{}, maximumTunnels), open: map[string]openTunnel{}, used: map[string]time.Time{},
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

// add lists a session until the returned function runs.
func (s *Server) add(session Session, end context.CancelFunc) (remove func()) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.open[session.ID] = openTunnel{session, end}
	return func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.open, session.ID)
	}
}

// EndShells waits until the commands of all shells got their signal. The context of Serve must have ended.
func (s *Server) EndShells() {
	for slices.ContainsFunc(s.Sessions(), func(session Session) bool { return session.Shell }) {
		time.Sleep(20 * time.Millisecond)
	}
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
		return // the controller moved, a node ended its use of the images or the backups, or a shell ended
	}
	if session.ID == "" {
		// The router and a link have no ticket that the controller can take back.
		socket.SetDeadline(time.Time{})
		defer context.AfterFunc(ctx, func() { workload.Close() })()
		Join(connection, workload)
		return
	}
	socket.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// After a half close, only the end of the workload side unblocks the last copy.
	defer context.AfterFunc(ctx, func() { socket.Close(); workload.Close() })()

	defer s.add(session, cancel)()
	log := s.log.With("device", session.Device.Fingerprint(), "workload", session.WorkloadID)
	log.Info("a tunnel is open")
	Join(connection, workload)
	log.Info("a tunnel ended")
}

// accept checks the ticket and connects to the workload. It tells the device about a refusal. The connection of
// the router and of a link has no session.
func (s *Server) accept(server context.Context, connection *tls.Conn) (Session, net.Conn, error) {
	ctx, cancel := context.WithTimeout(server, openTimeout)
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
	case backupProtocol:
		return Session{}, nil, s.serveBackup(connection, device)
	case shellProtocol:
		return Session{}, nil, s.serveShell(server, connection, device)
	case routeProtocol:
		workload, err := s.acceptRoute(server, connection, device)
		return Session{}, workload, err
	case linkProtocol:
		workload, err := s.acceptLink(server, connection, device)
		return Session{}, workload, err
	}
	var signed identity.SignedTicket
	if err := receive(connection, &signed); err != nil {
		return Session{}, nil, err
	}
	var session Session
	workload, err := s.reach(server, connection, func(ctx context.Context) (net.Conn, error) {
		ticket, err := s.check(signed, device, false)
		if err != nil {
			return nil, err
		}
		session = Session{ID: uuid.NewString(), Device: device, WorkloadID: ticket.WorkloadID}
		return s.Dial(ctx, ticket.WorkloadID, ticket.Port)
	})
	return session, workload, err
}

func (s *Server) check(signed identity.SignedTicket, device identity.PublicKey, shell bool) (identity.Ticket, error) {
	controller, err := s.Controller()
	if err != nil {
		return identity.Ticket{}, err
	}
	ticket, err := signed.Open(controller, device, time.Now())
	if err == nil && ticket.Shell != shell {
		err = errors.New("the ticket is for another kind of connection")
	}
	return ticket, err
}
