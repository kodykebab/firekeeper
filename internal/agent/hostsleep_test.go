package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

// TestRouterWakesHost opens a route to a host that answers only after a Wake-on-LAN packet.
func TestRouterWakesHost(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	routerKey, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	app, answer := net.Pipe()
	defer answer.Close()
	server, err := tunnel.NewServer(hostKey, log, tunnel.Handlers{
		Route: func(context.Context, identity.PublicKey, string) (net.Conn, error) { return app, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	card := model.NetworkCard{Address: []byte{2, 0, 0, 0, 0, 20}, Network: netip.MustParsePrefix("192.168.77.20/24")}
	var once sync.Once
	r := &routes{key: routerKey, log: log, sendWake: func(_ context.Context, got model.NetworkCard) error {
		if !got.Equal(card) {
			t.Errorf("a packet for %v", got)
		}
		once.Do(func() {
			listener, err := net.Listen("tcp", address)
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(func() { listener.Close() })
			go server.Serve(t.Context(), listener)
		})
		return nil
	}}
	target := model.RouteTarget{WorkloadPlace: model.WorkloadPlace{WorkloadID: "w1", NodeKey: hostKey.Public(), Addresses: []string{address}}}
	if _, err := r.dial(t.Context(), target); err == nil {
		t.Fatal("a host that may not sleep was woken")
	}
	target.NetworkCard = card
	started := time.Now()
	connection, err := r.dial(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if took := time.Since(started); took < wakeDelay || took > 10*time.Second {
		t.Errorf("the connection took %s", took)
	}
	// The end of the packets must not end the connection.
	time.Sleep(100 * time.Millisecond)
	go io.WriteString(answer, "hello")
	greeting := make([]byte, 5)
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(connection, greeting); err != nil || string(greeting) != "hello" {
		t.Errorf("%q, %v", greeting, err)
	}
}
