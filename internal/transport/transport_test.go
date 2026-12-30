package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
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

func TestReservedListener(t *testing.T) {
	bound, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, release := WithListener(t.Context(), bound)
	defer release()
	address := bound.Addr().String()
	if other, err := net.Listen("tcp", address); err == nil {
		other.Close()
		t.Fatal("lost the reservation")
	}
	server, err := Listen(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if other, err := Listen(ctx, address); err == nil {
		other.Close()
		t.Fatal("gave the same port to a second server")
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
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

// TestStalledStreams covers readers that stop while an agent sends them logs and files. The session uses the same connection.
func TestStalledStreams(t *testing.T) {
	keys := make([]identity.Key, 2)
	for index := range keys {
		var err error
		if keys[index], err = identity.NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	security, err := keys[0].ServerTLS()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/stalled" {
			<-request.Context().Done()
			return
		}
		io.Copy(io.Discard, request.Body)
	}), security)
	go server.ServeTLS(listener, "", "")
	defer server.Close()
	configuration, err := keys[1].ClientTLS(keys[0].Public())
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(configuration, []string{listener.Addr().String()})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range 8 {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://peer/stalled", endless{})
		if err != nil {
			t.Fatal(err)
		}
		go client.Do(request)
	}
	time.Sleep(300 * time.Millisecond) // the streams fill what they may
	heartbeat, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	request, err := http.NewRequestWithContext(heartbeat, http.MethodPost, "https://peer/session", strings.NewReader("a heartbeat"))
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal("the stalled streams block the others:", err)
	}
	response.Body.Close()
}

type endless struct{}

func (endless) Read(buffer []byte) (int, error) { return len(buffer), nil }
