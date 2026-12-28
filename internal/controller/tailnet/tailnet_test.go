package tailnet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/acmetest"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestNode takes a node through its life in a network that runs only on this computer.
func TestNode(t *testing.T) {
	if unwanted {
		t.Skip("this test needs the build tags of the README")
	}
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	authority := acmetest.Start(t)
	authority.Validate = func(string, string) error { return nil }
	t.Setenv("TS_DEBUG_ACME_DIRECTORY_URL", authority.DirectoryURL())
	quiet := func(string, ...any) {}
	control := &testcontrol.Server{
		DERPMap: integration.RunDERPAndSTUN(t, quiet, "127.0.0.1"), DNSConfig: &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "example.ts.net", RequireAuth: true, Logf: quiet,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)

	var log strings.Builder
	directory := filepath.Join(t.TempDir(), "tailnet")
	node := New(directory, slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err := node.Connect(); err == nil {
		t.Fatal("a node connects before the controller runs")
	}
	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	stop := run(node)
	if status := statusOf(t, node); status.GetState() != pb.TailnetState_TAILNET_STATE_OFF {
		t.Fatalf("a new controller is %v", status)
	}
	if err := node.Connect(); err != nil {
		t.Fatal(err)
	}
	login := waitFor(t, node, pb.TailnetState_TAILNET_STATE_NEEDS_LOGIN).GetLoginUrl()
	if err := node.Connect(); err != nil || statusOf(t, node).GetLoginUrl() != login {
		t.Errorf("a second call changes the login: %v", err)
	}
	if !control.CompleteAuth(login) {
		t.Fatalf("the network does not know the link %q", login)
	}
	const host = "firekeeper.example.ts.net"
	if status := waitFor(t, node, pb.TailnetState_TAILNET_STATE_ONLINE); status.GetHost() != host {
		t.Fatalf("online as %q", status.GetHost())
	}

	control.RequireAuth = false
	phone := &tsnet.Server{Dir: t.TempDir(), Hostname: "phone", Logf: quiet, UserLogf: quiet}
	t.Cleanup(func() { phone.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := phone.Up(ctx); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(authority.Root())
	browser := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: phone.Dial, TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
	visit := func() {
		t.Helper()
		var body []byte
		for deadline := time.Now().Add(20 * time.Second); string(body) != host; time.Sleep(100 * time.Millisecond) {
			response, err := browser.Get("https://" + host + "/")
			if err == nil {
				body, _ = io.ReadAll(response.Body)
				response.Body.Close()
			}
			if time.Now().After(deadline) {
				t.Fatalf("the phone cannot open the UI: %v, %q", err, body)
			}
		}
	}
	visit()

	// The controller knows each machine, and it reaches the machine without a Tailscale on its host.
	if status := statusOf(t, node); len(status.GetApiAddresses()) != 2 || status.GetApiAddresses()[1] != host+":7443" {
		t.Errorf("the addresses of the API: %q", status.GetApiAddresses())
	}
	peer := phoneMachine(t, node, phone)
	if peer.ID == "" || peer.Name != "phone.example.ts.net" {
		t.Errorf("the machine of the phone: %+v", peer)
	}

	// A restart needs no new login.
	stop()
	control.RequireAuth = true
	stop = run(node)
	defer func() { stop() }()
	waitFor(t, node, pb.TailnetState_TAILNET_STATE_ONLINE)
	visit()

	// The network ends each login after some months. The node then asks for a new one.
	setExpiry := func(at time.Time) {
		for _, machine := range control.AllNodes() {
			if machine.Name == host+"." {
				machine.KeyExpiry = at
				control.UpdateNode(machine)
			}
		}
	}
	setExpiry(time.Now().Add(-time.Minute))
	login = waitFor(t, node, pb.TailnetState_TAILNET_STATE_NEEDS_LOGIN).GetLoginUrl()
	setExpiry(time.Time{}) // this control server copies the expiry to the new key
	if !control.CompleteAuth(login) {
		t.Fatalf("the network does not know the second link %q", login)
	}
	waitFor(t, node, pb.TailnetState_TAILNET_STATE_ONLINE)
	visit()

	if err := node.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the keys stay on the disk: %v", err)
	}
	if status := statusOf(t, node); status.GetState() != pb.TailnetState_TAILNET_STATE_OFF {
		t.Errorf("after the end: %v", status)
	}
	if _, err := browser.Get("https://" + host + "/"); err == nil {
		t.Error("the UI still answers")
	}
	if err := node.Disconnect(t.Context()); err != nil {
		t.Errorf("a second end: %v", err)
	}
	stop()
	if strings.Contains(log.String(), "/auth/") {
		t.Errorf("the log has the login link: %s", &log)
	}
}

// phoneMachine calls the API from the phone and the phone from the controller.
func phoneMachine(t *testing.T, node *Node, phone *tsnet.Server) store.Machine {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	browser := &http.Client{Transport: &http.Transport{DialContext: phone.Dial, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true}}
	defer browser.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+statusOf(t, node).GetApiAddresses()[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := browser.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	caller, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := node.Machine(ctx, string(caller))
	if err != nil {
		t.Fatalf("who is %s: %v", caller, err)
	}
	listener, err := phone.Listen("tcp", ":7444")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address, _ := phone.TailscaleIPs()
	connection, err := node.Dial(ctx, "tcp", net.JoinHostPort(address.String(), "7444"))
	if err != nil {
		t.Fatalf("the controller cannot reach the phone: %v", err)
	}
	connection.Close()
	return machine
}

// run serves a page with the name of the visitor's target, and an API with the address of the caller, until stop.
func run(node *Node) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	self := httptest.NewUnstartedServer(nil)
	self.StartTLS()
	security := self.TLS.Clone()
	self.Close()
	go func() {
		defer close(done)
		node.Run(ctx, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			io.WriteString(writer, request.TLS.ServerName)
		}), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			io.WriteString(writer, request.RemoteAddr)
		}), security)
	}()
	for ready := false; !ready; time.Sleep(time.Millisecond) {
		node.mutex.Lock()
		ready = node.services != nil
		node.mutex.Unlock()
	}
	return func() { cancel(); <-done }
}

func statusOf(t *testing.T, node *Node) *pb.Tailnet {
	t.Helper()
	status, err := node.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func waitFor(t *testing.T, node *Node, want pb.TailnetState) *pb.Tailnet {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		status := statusOf(t, node)
		if status.GetState() == want {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %s, got %v", want, status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
