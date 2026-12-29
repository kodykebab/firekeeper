package router

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

type fixture struct {
	*testing.T
	server *httptest.Server
	router *Router
	dials  int
}

// newFixture starts a router whose route notes.local leads to the app.
func newFixture(t *testing.T, app http.HandlerFunc) *fixture {
	backend := httptest.NewServer(app)
	t.Cleanup(backend.Close)
	f := &fixture{T: t}
	f.router = New(func(ctx context.Context, target model.RouteTarget) (net.Conn, error) {
		f.dials++
		switch target.Host {
		case "stopped.local":
			return nil, errors.Join(ErrNotReady, errors.New("it is stopped"))
		case "offline.local":
			return nil, errors.New("no answer")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", backend.Listener.Addr().String())
	}, slog.New(slog.DiscardHandler))
	f.router.SetTargets([]model.RouteTarget{{Host: "notes.local"}, {Host: "stopped.local"}, {Host: "offline.local"}})
	f.server = httptest.NewServer(f.router)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fixture) get(host string, header http.Header) (*http.Response, string) {
	f.Helper()
	request, err := http.NewRequestWithContext(f.Context(), http.MethodGet, f.server.URL+"/list?all=1", nil)
	if err != nil {
		f.Fatal(err)
	}
	request.Host = host
	if header != nil {
		request.Header = header
	}
	response, err := f.server.Client().Do(request)
	if err != nil {
		f.Fatal(err)
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		f.Fatal(err)
	}
	return response, string(content)
}

func TestRequest(t *testing.T) {
	f := newFixture(t, func(writer http.ResponseWriter, request *http.Request) {
		io.WriteString(writer, strings.Join([]string{request.Host, request.URL.String(), request.Header.Get("X-Forwarded-For"),
			request.Header.Get("X-Forwarded-Host"), request.Header.Get("X-Forwarded-Proto")}, " "))
	})
	// A visitor must not choose the address that the app sees.
	response, body := f.get("Notes.local:8080", http.Header{"X-Forwarded-For": {"10.9.9.9"}})
	if want := "Notes.local:8080 /list?all=1 127.0.0.1 Notes.local:8080 http"; response.StatusCode != http.StatusOK || body != want {
		t.Errorf("%d %q, want %q", response.StatusCode, body, want)
	}
	f.get("notes.local.", nil)
	if f.dials != 1 {
		t.Errorf("%d connections for two requests", f.dials)
	}
	f.router.SetTargets(nil)
	if response, _ := f.get("notes.local", nil); response.StatusCode != http.StatusNotFound {
		t.Errorf("a removed route answers %d", response.StatusCode)
	}
}

// TestPublic checks that a stranger reaches only the workload of the public port, and learns nothing about the others.
func TestPublic(t *testing.T) {
	f := newFixture(t, func(writer http.ResponseWriter, request *http.Request) {
		io.WriteString(writer, strings.Join([]string{request.Host, request.Header.Get("X-Forwarded-For"), request.Header.Get("X-Forwarded-Proto")}, " "))
	})
	home := f.server
	open := func(port uint16) {
		f.server = httptest.NewServer(f.router.Public(port))
		t.Cleanup(f.server.Close)
	}
	open(443)
	if response, _ := f.get("notes.local", nil); response.StatusCode != http.StatusNotFound || f.dials != 0 {
		t.Errorf("a private workload answers %d in the internet", response.StatusCode)
	}
	f.router.SetTargets([]model.RouteTarget{{Host: "notes.local", PublicPort: 443}, {Host: "stopped.local", PublicPort: 8443}, {Host: "photos.local"}})
	for _, host := range []string{"nas.example.ts.net", "photos.local"} {
		response, body := f.get(host, http.Header{"X-Forwarded-For": {"203.0.113.9"}, "X-Forwarded-Proto": {"https"}})
		if want := host + " 203.0.113.9 https"; response.StatusCode != http.StatusOK || body != want {
			t.Errorf("%d %q, want %q", response.StatusCode, body, want)
		}
	}
	open(8443)
	if response, body := f.get("nas.example.ts.net:8443", nil); response.StatusCode != http.StatusServiceUnavailable || strings.Contains(body, "stopped.local") {
		t.Errorf("a stopped app answers %d: %s", response.StatusCode, body)
	}

	// Strangers can use up only their own requests.
	for range maximumRequests {
		f.router.publicRequests <- struct{}{}
	}
	if response, _ := f.get("nas.example.ts.net", nil); response.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("one request too many answers %d", response.StatusCode)
	}
	f.server = home
	if response, _ := f.get("notes.local", nil); response.StatusCode != http.StatusOK {
		t.Errorf("the home gets %d while the internet is busy", response.StatusCode)
	}
}

// TestCloudflare checks the same for the names in Cloudflare.
func TestCloudflare(t *testing.T) {
	f := newFixture(t, func(writer http.ResponseWriter, request *http.Request) {
		io.WriteString(writer, strings.Join([]string{request.Host, strings.Join(request.Header["X-Forwarded-For"], "|"), request.Header.Get("X-Forwarded-Proto")}, " "))
	})
	f.server = httptest.NewServer(f.router.Cloudflare())
	t.Cleanup(f.server.Close)
	f.router.SetTargets([]model.RouteTarget{{Host: "notes.local", PublicHost: "notes.example.com"}, {Host: "photos.local"}})
	response, body := f.get("Notes.example.com", http.Header{
		"X-Forwarded-For": {"10.9.9.9, 203.0.113.9"}, "Cf-Connecting-Ip": {"203.0.113.9"}, "X-Forwarded-Proto": {"https"},
	})
	if want := "Notes.example.com 203.0.113.9 https"; response.StatusCode != http.StatusOK || body != want {
		t.Errorf("%d %q, want %q", response.StatusCode, body, want)
	}
	for _, host := range []string{"notes.local", "photos.local", ""} {
		if response, _ := f.get(host, nil); response.StatusCode != http.StatusNotFound {
			t.Errorf("%q answers %d in the internet", host, response.StatusCode)
		}
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, _ := http.NewRequest(http.MethodGet, f.server.URL+"/list?all=1", nil)
	request.Host = "notes.example.com"
	request.Header.Set("X-Forwarded-Proto", "http")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if target := response.Header.Get("Location"); response.StatusCode != http.StatusPermanentRedirect || target != "https://notes.example.com/list?all=1" {
		t.Errorf("a request without HTTPS gets %d %q", response.StatusCode, target)
	}
}

func TestFailures(t *testing.T) {
	f := newFixture(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	for host, want := range map[string]struct {
		status int
		text   string
	}{
		"unknown.local": {http.StatusNotFound, "No app of this cluster"},
		"stopped.local": {http.StatusServiceUnavailable, "is not ready"},
		"offline.local": {http.StatusServiceUnavailable, "is not reachable"},
		"notes.local":   {http.StatusBadGateway, "gave no answer"},
	} {
		response, body := f.get(host, nil)
		if response.StatusCode != want.status || !strings.Contains(body, want.text) || response.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s", host, response.StatusCode, body)
		}
	}
}

// TestUpgrade checks a connection that changes its protocol, as a WebSocket does.
func TestUpgrade(t *testing.T) {
	f := newFixture(t, func(writer http.ResponseWriter, request *http.Request) {
		connection, buffer, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		io.WriteString(connection, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+request.Header.Get("Upgrade")+"\r\n\r\n")
		line, _ := buffer.ReadString('\n')
		io.WriteString(connection, strings.ToUpper(line))
	})
	connection, err := net.Dial("tcp", f.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(connection, "GET / HTTP/1.1\r\nHost: notes.local\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	reader := bufio.NewReader(connection)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("%v, %v", response, err)
	}
	io.WriteString(connection, "hello\n")
	if line, err := reader.ReadString('\n'); line != "HELLO\n" {
		t.Errorf("%q, %v", line, err)
	}
}

// TestPrivateAgain checks that strangers lose their open connections when an app becomes private, and only then.
func TestPrivateAgain(t *testing.T) {
	waiting := make(chan struct{}, 1)
	f := newFixture(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Upgrade") == "" {
			waiting <- struct{}{}
			<-request.Context().Done()
			return
		}
		connection, buffer, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		io.WriteString(connection, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		io.Copy(connection, buffer)
	})
	public := model.RouteTarget{Host: "notes.local", WorkloadPlace: model.WorkloadPlace{WorkloadID: "notes"}, PublicPort: 443}
	f.router.SetTargets([]model.RouteTarget{public})
	internet := httptest.NewServer(f.router.Public(443))
	t.Cleanup(internet.Close)
	open := func(server *httptest.Server) (net.Conn, *bufio.Reader) {
		t.Helper()
		connection, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { connection.Close() })
		connection.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(connection, "GET / HTTP/1.1\r\nHost: notes.local\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		reader := bufio.NewReader(connection)
		if response, err := http.ReadResponse(reader, nil); err != nil || response.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("%v, %v", response, err)
		}
		return connection, reader
	}
	echoes := func(connection net.Conn, reader *bufio.Reader) error {
		io.WriteString(connection, "hello\n")
		_, err := reader.ReadString('\n')
		return err
	}
	stranger, strangerReader := open(internet)
	home, homeReader := open(f.server)

	moved := public
	moved.Addresses = []string{"192.168.1.9:7444"}
	f.router.SetTargets([]model.RouteTarget{moved})
	if err := echoes(stranger, strangerReader); err != nil {
		t.Errorf("a new address of the node cuts off a stranger: %v", err)
	}
	status := make(chan int)
	go func() {
		response, err := http.Get(internet.URL)
		if err != nil {
			t.Error(err)
			status <- 0
			return
		}
		response.Body.Close()
		status <- response.StatusCode
	}()
	<-waiting

	moved.PublicPort = 0
	f.router.SetTargets([]model.RouteTarget{moved})
	if got := <-status; got != http.StatusNotFound {
		t.Errorf("a stranger who waits for the answer gets %d", got)
	}
	if _, err := strangerReader.ReadByte(); err != io.EOF {
		t.Errorf("the connection of a stranger stays open: %v", err)
	}
	if err := echoes(home, homeReader); err != nil {
		t.Errorf("the home loses its connection: %v", err)
	}
}

// TestStream checks that a part of an answer arrives before the answer is complete.
func TestStream(t *testing.T) {
	release := make(chan struct{})
	f := newFixture(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(writer, "data: one\n\n")
		http.NewResponseController(writer).Flush()
		<-release
	})
	defer close(release)
	request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, f.server.URL, nil)
	request.Host = "notes.local"
	response, err := f.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if line, err := bufio.NewReader(response.Body).ReadString('\n'); line != "data: one\n" {
		t.Errorf("%q, %v", line, err)
	}
}
