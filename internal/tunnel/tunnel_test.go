package tunnel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
)

// fixture is a server on a real listener whose workload "w1" runs the service on port 80.
type fixture struct {
	*testing.T
	controller, agent, device identity.Key
	server                    *Server
	address                   string
	moves                     chan Move
}

func newFixture(t *testing.T, service func(*net.TCPConn)) *fixture {
	t.Helper()
	f := &fixture{T: t, moves: make(chan Move, 1)}
	for _, key := range []*identity.Key{&f.controller, &f.agent, &f.device} {
		var err error
		if *key, err = identity.NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	workload := f.listen()
	go func() {
		for {
			connection, err := workload.Accept()
			if err != nil {
				return
			}
			go service(connection.(*net.TCPConn))
		}
	}()
	var err error
	f.server, err = NewServer(f.agent, slog.New(slog.DiscardHandler), Handlers{Controller: func() (identity.PublicKey, error) { return f.controller.Public(), nil }, Dial: func(ctx context.Context, id string, port uint16) (net.Conn, error) {
		if id != "w1" || port != 80 {
			return nil, errors.New("no such workload")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", workload.Addr().String())
	}, Moved: func(_ context.Context, move Move) error {
		if move.Epoch < 2 {
			return errors.New("an old controller")
		}
		f.moves <- move
		return nil
	}, Registry: func(node identity.PublicKey) (http.Handler, error) {
		if !node.Equal(f.device.Public()) {
			return nil, errors.New("not a node")
		}
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) { io.Copy(writer, request.Body) }), nil
	}, Backup: func(node identity.PublicKey, repository string) (http.Handler, error) {
		if !node.Equal(f.device.Public()) || repository != "notes-1" {
			return nil, errors.New("no such repository")
		}
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) { io.Copy(writer, request.Body) }), nil
	}, Route: func(ctx context.Context, router identity.PublicKey, id string) (net.Conn, error) {
		if !router.Equal(f.device.Public()) || id != "w1" {
			return nil, errors.New("no such route")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", workload.Addr().String())
	}, Link: func(ctx context.Context, node identity.PublicKey, id string, port uint16) (net.Conn, error) {
		if !node.Equal(f.device.Public()) || id != "w1" || port != 5432 {
			return nil, errors.New("no such link")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", workload.Addr().String())
	}})
	if err != nil {
		t.Fatal(err)
	}
	listener := f.listen()
	f.address = listener.Addr().String()
	go f.server.Serve(t.Context(), listener)
	return f
}

func (f *fixture) listen() net.Listener {
	f.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { listener.Close() })
	return listener
}

func (f *fixture) ticket(id string, port uint16) identity.SignedTicket {
	f.Helper()
	ticket, err := f.controller.SignTicket(identity.Ticket{Device: f.device.Public(), WorkloadID: id, Port: port, ExpiresAt: time.Now().Add(identity.TicketLifetime)})
	if err != nil {
		f.Fatal(err)
	}
	return ticket
}

func (f *fixture) open() net.Conn {
	f.Helper()
	connection, err := Open(f.Context(), f.device, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, f.ticket("w1", 80))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { connection.Close() })
	connection.SetDeadline(time.Now().Add(10 * time.Second))
	return connection
}

func (f *fixture) waitForSessions(count int) {
	f.Helper()
	for deadline := time.Now().Add(5 * time.Second); len(f.server.Sessions()) != count; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatalf("%d tunnels are open, want %d", len(f.server.Sessions()), count)
		}
	}
}

// TestHalfClose checks that a workload can answer after the device sent everything.
func TestHalfClose(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) {
		defer connection.Close()
		content, _ := io.ReadAll(connection)
		connection.Write([]byte(strings.ToUpper(string(content))))
	})
	connection := f.open()
	sent := strings.Repeat("firekeeper ", 100_000)
	go func() {
		io.WriteString(connection, sent)
		connection.(interface{ CloseWrite() error }).CloseWrite()
	}()
	if answer, err := io.ReadAll(connection); err != nil || string(answer) != strings.ToUpper(sent) {
		t.Errorf("%d bytes, %v", len(answer), err)
	}
	f.waitForSessions(0)
}

func TestServerCloseEndsIdleTunnel(t *testing.T) {
	ended := make(chan struct{})
	f := newFixture(t, func(connection *net.TCPConn) {
		io.Copy(io.Discard, connection)
		close(ended)
	})
	connection := f.open()
	f.waitForSessions(1)
	session := f.server.Sessions()[0]
	if !session.Device.Equal(f.device.Public()) || session.WorkloadID != "w1" {
		t.Errorf("%+v", session)
	}
	// The half close leaves only the copy from the silent workload.
	connection.(interface{ CloseWrite() error }).CloseWrite()
	<-ended
	f.server.Close(session.ID)
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Error("the tunnel is still open")
	}
	f.waitForSessions(0)
}

func TestRefusals(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { connection.Close() })
	other, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		device identity.Key
		agent  identity.PublicKey
		ticket identity.SignedTicket
		want   error
	}{
		"another port":     {f.device, f.agent.Public(), f.ticket("w1", 81), ErrRefused},
		"another workload": {f.device, f.agent.Public(), f.ticket("w2", 80), ErrRefused},
		"another device":   {other, f.agent.Public(), f.ticket("w1", 80), ErrRefused},
		"another agent":    {f.device, other.Public(), f.ticket("w1", 80), identity.ErrWrongKey},
		"no ticket":        {f.device, f.agent.Public(), identity.SignedTicket{}, ErrRefused},
	} {
		if _, err := Open(t.Context(), test.device, Node{Key: test.agent, Addresses: []string{f.address}}, test.ticket); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.waitForSessions(0)
}

// TestSilentConnections checks that connections without a ticket cannot use up the server.
func TestSilentConnections(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { io.Copy(connection, connection) })
	var silent []net.Conn
	for range maximumTunnels {
		connection, err := net.Dial("tcp", f.address)
		if err != nil {
			t.Fatal(err)
		}
		defer connection.Close()
		silent = append(silent, connection)
	}
	for deadline := time.Now().Add(5 * time.Second); len(f.server.slots) < maximumTunnels; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections", len(f.server.slots))
		}
	}
	if _, err := Open(t.Context(), f.device, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, f.ticket("w1", 80)); err == nil {
		t.Error("the server exceeded its limit")
	}
	for _, connection := range silent {
		connection.Close()
	}
	for deadline := time.Now().Add(5 * time.Second); len(f.server.slots) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slots are not free again")
		}
	}
	f.open()
}

// TestReplacedController checks that a restored controller ends the trust in the old key.
func TestReplacedController(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { connection.Close() })
	old, trusted := f.ticket("w1", 80), f.controller.Public()
	f.server.Controller = func() (identity.PublicKey, error) { return trusted, nil }
	if _, err := f.server.check(old, f.device.Public(), false); err != nil {
		t.Fatal(err)
	}
	trusted = f.agent.Public()
	if _, err := f.server.check(old, f.device.Public(), false); err == nil {
		t.Error("a ticket of the replaced controller was accepted")
	}
}

// TestMove checks that only the saved controller can send an agent to another address.
func TestMove(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { connection.Close() })
	announce := func(from identity.Key, epoch uint64) error {
		return Announce(t.Context(), from, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, Move{Epoch: epoch, Addresses: []string{"192.0.2.1:7443"}})
	}
	if err := announce(f.device, 2); err == nil {
		t.Error("a device moved the agent")
	}
	if err := announce(f.controller, 1); !errors.Is(err, ErrRefused) {
		t.Errorf("an old controller: %v", err)
	}
	if len(f.moves) != 0 {
		t.Error("the agent followed a refused message")
	}
	if err := announce(f.controller, 2); err != nil {
		t.Fatal(err)
	}
	if move := <-f.moves; move.Epoch != 2 || move.Addresses[0] != "192.0.2.1:7443" {
		t.Errorf("%+v", move)
	}
}

// TestRegistry sends two requests through one connection, and one with a key that is not allowed.
func TestRegistry(t *testing.T) {
	f := newFixture(t, func(*net.TCPConn) {})
	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return OpenRegistry(ctx, f.device, Node{Key: f.agent.Public(), Addresses: []string{f.address}})
	}}}
	defer client.CloseIdleConnections()
	for _, text := range []string{"first", strings.Repeat("a layer", 100_000)} {
		response, err := client.Post("http://images/v2/", "", strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(response.Body)
		response.Body.Close()
		if string(content) != text || err != nil {
			t.Errorf("%d bytes came back, %v", len(content), err)
		}
	}
	if _, err := OpenRegistry(t.Context(), f.controller, Node{Key: f.agent.Public(), Addresses: []string{f.address}}); !errors.Is(err, ErrRefused) {
		t.Errorf("another key: %v", err)
	}
}

func TestBackup(t *testing.T) {
	f := newFixture(t, func(*net.TCPConn) {})
	open := func(key identity.Key, repository string) (net.Conn, error) {
		return OpenBackup(t.Context(), key, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, repository)
	}
	client := http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return open(f.device, "notes-1") }}}
	defer client.CloseIdleConnections()
	text := strings.Repeat("a blob", 100_000)
	response, err := client.Post("http://backups/", "", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if content, err := io.ReadAll(response.Body); string(content) != text || err != nil {
		t.Errorf("%d bytes came back, %v", len(content), err)
	}
	if _, err := open(f.device, "notes-2"); !errors.Is(err, ErrRefused) {
		t.Errorf("another repository: %v", err)
	}
	if _, err := open(f.controller, "notes-1"); !errors.Is(err, ErrRefused) {
		t.Errorf("another key: %v", err)
	}
}

// TestRoute checks that only the router gets a connection, and that the controller sees no session to close.
func TestRoute(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { io.Copy(connection, connection); connection.Close() })
	open := func(key identity.Key, id string) (net.Conn, error) {
		return OpenRoute(t.Context(), key, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, id)
	}
	connection, err := open(f.device, "w1")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(connection, "hello")
	answer := make([]byte, 5)
	if _, err := io.ReadFull(connection, answer); err != nil || string(answer) != "hello" {
		t.Errorf("%q, %v", answer, err)
	}
	f.waitForSessions(0)
	if _, err := open(f.device, "w2"); !errors.Is(err, ErrRefused) {
		t.Errorf("another workload: %v", err)
	}
	if _, err := open(f.controller, "w1"); !errors.Is(err, ErrRefused) {
		t.Errorf("another key: %v", err)
	}
}

func TestLink(t *testing.T) {
	f := newFixture(t, func(connection *net.TCPConn) { io.Copy(connection, connection); connection.Close() })
	open := func(key identity.Key, id string, port uint16) error {
		connection, err := OpenLink(t.Context(), key, Node{Key: f.agent.Public(), Addresses: []string{f.address}}, id, port)
		if err == nil {
			connection.Close()
		}
		return err
	}
	if err := open(f.device, "w1", 5432); err != nil {
		t.Error(err)
	}
	for what, err := range map[string]error{"another key": open(f.controller, "w1", 5432), "another workload": open(f.device, "w2", 5432), "another port": open(f.device, "w1", 80)} {
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", what, err)
		}
	}
}
