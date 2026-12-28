package transport

import (
	"crypto/tls"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
)

// TestDial covers a computer in a foreign network, where a stranger has the address of the peer.
func TestDial(t *testing.T) {
	keys := make([]identity.Key, 3)
	for index := range keys {
		var err error
		if keys[index], err = identity.NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	peer, stranger, own := keys[0], keys[1], keys[2]
	listen := func(accept func(net.Conn)) string {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		go func() {
			for {
				connection, err := listener.Accept()
				if err != nil {
					return
				}
				t.Cleanup(func() { connection.Close() })
				go accept(connection)
			}
		}()
		return listener.Addr().String()
	}
	secure := func(key identity.Key) string {
		configuration, err := key.ServerTLS()
		if err != nil {
			t.Fatal(err)
		}
		return listen(func(connection net.Conn) { tls.Server(connection, configuration).HandshakeContext(t.Context()) })
	}
	right, wrong, silent, closed := secure(peer), secure(stranger), listen(func(net.Conn) {}), "127.0.0.1:1"
	configuration, err := own.ClientTLS(peer.Public())
	if err != nil {
		t.Fatal(err)
	}
	for name, addresses := range map[string][]string{
		"only the peer": {right}, "a stranger first": {wrong, right}, "a silent device first": {silent, right}, "nothing there first": {closed, right}, "the peer first": {right, wrong, silent},
	} {
		started := time.Now()
		connection, err := Dial(t.Context(), nil, addresses, configuration)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if address := connection.RemoteAddr().String(); address != right || time.Since(started) > 2*time.Second {
			t.Errorf("%s: connected to %s after %s", name, address, time.Since(started))
		}
		connection.Close()
	}
	if _, err := Dial(t.Context(), nil, []string{closed, wrong}, configuration); !errors.Is(err, identity.ErrWrongKey) {
		t.Errorf("only a stranger: %v", err)
	}
	if _, err := Dial(t.Context(), nil, nil, configuration); err == nil {
		t.Error("connected without an address")
	}
}

func TestListenRefusesPublicAddresses(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", "[::]:0", "8.8.8.8:0", "100.128.0.1:0", "[2001:4860::1]:0", "[::ffff:8.8.8.8]:0"} {
		if listener, err := Listen(t.Context(), address); !errors.Is(err, ErrPublicAddress) {
			t.Errorf("%s: got %v, %v", address, listener, err)
		}
	}
	for _, address := range []string{":7443", "localhost:7443"} {
		if _, err := Listen(t.Context(), address); err == nil {
			t.Errorf("%s was accepted", address)
		}
	}
	listener, err := Listen(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
}
