package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"testing"
)

// TestListenFollowsTheConfiguration covers a bad address, a new address and a host without a network.
func TestListenFollowsTheConfiguration(t *testing.T) {
	var wanted []string
	var failure error
	a := &access{
		wanted: func(context.Context) ([]string, error) { return wanted, failure }, log: slog.New(slog.DiscardHandler),
		serve: func(net.Listener) {}, listeners: map[string]net.Listener{},
	}
	defer a.close()
	wanted = []string{"0.0.0.0:0", "8.8.8.8:0", "127.0.0.1:0"}
	first := a.listen(t.Context())
	if len(first) != 1 || first[0] == "127.0.0.1:0" {
		t.Fatalf("addresses %q", first)
	}
	if again := a.listen(t.Context()); len(again) != 1 || again[0] != first[0] {
		t.Errorf("a new session moved the listener from %q to %q", first, again)
	}
	wanted, failure = nil, errors.New("no network")
	if addresses := a.listen(t.Context()); len(addresses) != 0 || len(a.listeners) != 1 {
		t.Errorf("without a network: %q, %d listeners", addresses, len(a.listeners))
	}
	wanted, failure = []string{"[::1]:0"}, nil
	if addresses := a.listen(t.Context()); len(addresses) != 1 {
		t.Errorf("addresses %q", addresses)
	}
	if connection, err := net.Dial("tcp", first[0]); err == nil {
		connection.Close()
		t.Error("the old listener is still open")
	}
}
