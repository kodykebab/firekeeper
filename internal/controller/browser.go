package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/web"
)

const (
	apiPrefix        = "/firekeeper.v1."
	sessionCookie    = "__Host-firekeeper"
	sessionLifetime  = 12 * time.Hour
	ceremonyLifetime = 5 * time.Minute
	maximumTokens    = 1000
)

// browserServer serves the web UI in the tailnet. A passkey opens a session, and each call of the session acts with the
// key of its device.
type browserServer struct {
	*Controller
	files      fs.FS
	api        http.Handler
	sessions   tokens[browserSession]
	ceremonies tokens[ceremony]
}

type browserSession struct {
	key   identity.Key
	until time.Time
}

func newBrowserServer(c *Controller, api http.Handler, files fs.FS) *browserServer {
	return &browserServer{
		Controller: c, files: files, api: api,
		sessions: tokens[browserSession]{lifetime: sessionLifetime}, ceremonies: tokens[ceremony]{lifetime: ceremonyLifetime},
	}
}

func (s *browserServer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	// TLS proves the name, because there is a certificate only for the name in the tailnet.
	host := request.TLS.ServerName
	if request.Host != host {
		http.Error(writer, "wrong host", http.StatusForbidden)
		return
	}
	workloadID, isTerminal := strings.CutPrefix(request.URL.Path, web.TerminalPath)
	if request.Method == http.MethodGet && !isTerminal {
		appearance, err := request.Cookie("__Host-firekeeper-appearance")
		web.ServeFile(s.files, writer, request, err == nil && appearance.Value == "bonfire")
		return
	}
	if request.Header.Get("Origin") != "https://"+host {
		http.Error(writer, "wrong origin", http.StatusForbidden)
		return
	}
	if step, ok := strings.CutPrefix(request.URL.Path, passkeyPath); ok {
		s.servePasskey(writer, request, host, step)
		return
	}
	session, ok := s.session(request)
	if !ok {
		http.Error(writer, "the session ended", http.StatusUnauthorized)
		return
	}
	// The end of the session also ends its streams and terminals.
	ctx, cancel := context.WithDeadline(context.WithValue(request.Context(), peerKeyContext{}, session.key.Public()), session.until)
	defer cancel()
	request = request.WithContext(ctx)
	switch {
	case isTerminal:
		web.ServeTerminal(writer, request, func(ctx context.Context) (*tunnel.Shell, error) { return s.openShell(ctx, session.key, workloadID) })
	case strings.HasPrefix(request.URL.Path, apiPrefix):
		s.api.ServeHTTP(writer, request)
	default:
		http.NotFound(writer, request)
	}
}

func (s *browserServer) session(request *http.Request) (browserSession, bool) {
	cookie, err := request.Cookie(sessionCookie)
	if err != nil {
		return browserSession{}, false
	}
	return s.sessions.find(cookie.Value)
}

func (s *browserServer) openSession(writer http.ResponseWriter, key identity.Key) error {
	token, err := s.sessions.add(browserSession{key: key, until: time.Now().Add(sessionLifetime)})
	if err == nil {
		http.SetCookie(writer, newSessionCookie(token, int(sessionLifetime.Seconds())))
	}
	return err
}

func (s *browserServer) closeSession(writer http.ResponseWriter, request *http.Request) {
	if cookie, err := request.Cookie(sessionCookie); err == nil {
		s.sessions.take(cookie.Value)
	}
	http.SetCookie(writer, newSessionCookie("", -1))
}

func newSessionCookie(token string, lifetimeSeconds int) *http.Cookie {
	return &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: lifetimeSeconds, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
}

// openShell connects to the node in place of the browser, which cannot prove a key to it.
func (s *browserServer) openShell(ctx context.Context, key identity.Key, workloadID string) (*tunnel.Shell, error) {
	const procedure = pbconnect.AccessServiceCreateTicketProcedure
	allowed, err := guard{s.Controller}.authorize(ctx, procedure)
	if err != nil {
		return nil, err
	}
	response, err := accessService{s.Controller}.CreateTicket(allowed, connect.NewRequest(&pb.CreateTicketRequest{WorkloadId: workloadID, Shell: true}))
	if err != nil {
		return nil, guard{s.Controller}.publicError(procedure, err)
	}
	ticket := identity.SignedTicket{Content: response.Msg.GetTicket(), Signature: response.Msg.GetSignature()}
	return tunnel.OpenShell(ctx, key, tunnel.Node{Key: response.Msg.GetAgentPublicKey(), Addresses: response.Msg.GetAgentAddresses(), Dial: s.dial}, ticket, true, nil)
}

// tokens keeps values under random names until they expire. A restart of the controller forgets them.
type tokens[Value any] struct {
	lifetime time.Duration
	mutex    sync.Mutex
	entries  map[string]tokenEntry[Value]
}

type tokenEntry[Value any] struct {
	value Value
	until time.Time
}

func (t *tokens[Value]) add(value Value) (string, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	now := time.Now()
	for token, entry := range t.entries {
		if now.After(entry.until) {
			delete(t.entries, token)
		}
	}
	if len(t.entries) >= maximumTokens {
		return "", errors.New("too many sessions, try again later")
	}
	if t.entries == nil {
		t.entries = map[string]tokenEntry[Value]{}
	}
	token := rand.Text()
	t.entries[token] = tokenEntry[Value]{value, now.Add(t.lifetime)}
	return token, nil
}

func (t *tokens[Value]) find(token string) (Value, bool) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	entry, ok := t.entries[token]
	if !ok || time.Now().After(entry.until) {
		return *new(Value), false
	}
	return entry.value, true
}

// take is find for a value that works once.
func (t *tokens[Value]) take(token string) (Value, bool) {
	value, ok := t.find(token)
	t.mutex.Lock()
	defer t.mutex.Unlock()
	_, present := t.entries[token] // another call can be faster
	delete(t.entries, token)
	return value, ok && present
}
