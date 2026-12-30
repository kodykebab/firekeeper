package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/net/websocket"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/web"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return r(request) }

func TestUIServerGuardsTheDeviceKey(t *testing.T) {
	const address = "127.0.0.1:1234"
	reached := 0
	controller := roundTrip(func(request *http.Request) (*http.Response, error) {
		reached++
		if request.URL.Host != "controller.firekeeper" || request.Header.Get("Authorization") != "" {
			t.Errorf("the controller got %s with %v", request.URL, request.Header)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("answer")), Header: http.Header{}}, nil
	})
	ui := newUIServer(address, controller, fstest.MapFS{"index.html": {Data: []byte("page")}, "assets/a.js": {Data: []byte("script")}})
	call := func(path, host, origin, token, body string) (int, string) {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Host = host
		request.Header.Set("Origin", origin)
		request.Header.Set("Authorization", "Bearer "+token)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		return answer.Code, answer.Body.String()
	}
	const api, origin = "/firekeeper.v1.NodeService/List", "http://" + address
	for name, attempt := range map[string][3]string{
		"no token":      {address, origin, ""},
		"wrong token":   {address, origin, "x"},
		"other website": {address, "https://evil.example", ui.token},
		"renamed host":  {"evil.example", origin, ui.token},
	} {
		if code, _ := call(api, attempt[0], attempt[1], attempt[2], ""); code < 400 {
			t.Errorf("%s: got %d", name, code)
		}
	}
	if reached > 0 {
		t.Fatal("a refused call reached the controller")
	}

	link := `{"code":"` + ui.code + `"}`
	if code, _ := call("/session", address, "https://evil.example", "", link); code != http.StatusForbidden {
		t.Errorf("a code from another website: %d", code)
	}
	if code, body := call("/session", address, origin, "", link); code != 200 || !strings.Contains(body, ui.token) {
		t.Errorf("the first use of the code: %d, %s", code, body)
	}
	if code, _ := call("/session", address, origin, "", link); code != http.StatusForbidden {
		t.Errorf("the second use of the code: %d", code)
	}
	if code, body := call(api, address, origin, ui.token, ""); code != 200 || body != "answer" {
		t.Errorf("a good call: %d, %s", code, body)
	}

	ui.code, ui.codeUntil = "old", time.Now().Add(-time.Second)
	if code, _ := call("/session", address, origin, "", `{"code":"old"}`); code != http.StatusForbidden {
		t.Errorf("an old code: %d", code)
	}
	for path, want := range map[string]string{"/assets/a.js": "script", "/stacks/notes": "page", "/../../etc/passwd": "page"} {
		request := httptest.NewRequest(http.MethodGet, "http://"+address+path, nil)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		if answer.Body.String() != want || answer.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %d %s", path, answer.Code, answer.Body)
		}
	}
}

// TestTerminalInTheBrowser connects a WebSocket through `fk ui` to a node that runs commands.
func TestTerminalInTheBrowser(t *testing.T) {
	keys := make([]identity.Key, 3)
	for index := range keys {
		var err error
		if keys[index], err = identity.NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	controller, node, device := keys[0], keys[1], keys[2]
	server, err := tunnel.NewServer(node, slog.New(slog.DiscardHandler), tunnel.Handlers{
		Controller: func() (identity.PublicKey, error) { return controller.Public(), nil },
		Awake: func(_ context.Context, workloadID string) (string, func(), error) {
			if workloadID != "w1" {
				return "", nil, errors.New("no such workload")
			}
			return "c1", func() {}, nil
		},
		Exec: func(_ context.Context, _ string, request runtime.ExecRequest) (int, error) {
			size := <-request.Sizes
			line, err := bufio.NewReader(request.Input).ReadString('\n')
			fmt.Fprintf(request.Output, "%d x %d: %s", size.Rows, size.Columns, line)
			return 5, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeListener, uiListener := listen(t), listen(t)
	go server.Serve(t.Context(), nodeListener)
	address := uiListener.Addr().String()
	ui := newUIServer(address, nil, fstest.MapFS{})
	ui.openShell = func(ctx context.Context, workloadID string, terminal bool, command []string) (*tunnel.Shell, error) {
		ticket, err := controller.SignTicket(identity.Ticket{Device: device.Public(), WorkloadID: workloadID, Shell: true, ExpiresAt: time.Now().Add(identity.TicketLifetime)})
		if err != nil {
			return nil, err
		}
		return tunnel.OpenShell(ctx, device, tunnel.Node{Key: node.Public(), Addresses: []string{nodeListener.Addr().String()}}, ticket, terminal, command)
	}
	go ui.serve(t.Context(), uiListener)
	open := func(origin, token, workloadID string) (*websocket.Conn, error) {
		configuration, err := websocket.NewConfig("ws://"+address+"/terminal/"+workloadID, origin)
		if err != nil {
			t.Fatal(err)
		}
		configuration.Protocol = []string{web.TerminalProtocol, token}
		return websocket.DialConfig(configuration)
	}

	if _, err := open("http://evil.example", ui.token, "w1"); err == nil {
		t.Error("another website opened a terminal")
	}
	if _, err := open("http://"+address, "guess", "w1"); err == nil {
		t.Error("a wrong token opened a terminal")
	}
	browser, err := open("http://"+address, ui.token, "w1")
	if err != nil {
		t.Fatal(err)
	}
	websocket.Message.Send(browser, `{"rows":33,"columns":99}`)
	websocket.Message.Send(browser, []byte("hello\n"))
	var output string
	var end web.TerminalEnd
	for end.ExitCode == 0 && end.Error == "" {
		var message []byte
		if err := websocket.Message.Receive(browser, &message); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(message, &end) != nil {
			output += string(message)
		}
	}
	if output != "33 x 99: hello\n" || end.ExitCode != 5 {
		t.Errorf("output %q, end %+v", output, end)
	}

	refused, err := open("http://"+address, ui.token, "w2")
	if err != nil {
		t.Fatal(err)
	}
	if err := websocket.JSON.Receive(refused, &end); err != nil || !strings.Contains(end.Error, "no such workload") {
		t.Errorf("%+v, %v", end, err)
	}
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestUIAppearance(t *testing.T) {
	files := fstest.MapFS{
		"index.html":            {Data: []byte("carbon")},
		"bonfire/index.html":    {Data: []byte("bonfire")},
		"bonfire/assets/app.js": {Data: []byte("script")},
	}
	path := filepath.Join(t.TempDir(), "appearance.json")
	launch := func(address, choice string) *uiServer {
		ui := newUIServer(address, nil, files)
		ui.appearancePath = path
		if err := ui.chooseAppearance(choice); err != nil {
			t.Fatal(err)
		}
		return ui
	}
	ui := launch("127.0.0.1:8001", "")
	check := func(want string) {
		t.Helper()
		request := httptest.NewRequest("GET", "http://"+ui.address+"/settings", nil)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		if answer.Body.String() != want || answer.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got %d %q, want %s", answer.Code, answer.Body.String(), want)
		}
	}
	check("carbon")
	save := func(method, origin, token, value string, want int) {
		t.Helper()
		request := httptest.NewRequest(method, "http://"+ui.address+"/appearance", strings.NewReader(value))
		request.Header.Set("Origin", origin)
		request.Header.Set("Authorization", "Bearer "+token)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		if answer.Code != want {
			t.Fatalf("save %q: got %d, want %d", value, answer.Code, want)
		}
	}
	origin := "http://" + ui.address
	save("POST", "https://other.example", ui.token, "bonfire", 403)
	save("POST", origin, "", "bonfire", 401)
	save("GET", origin, ui.token, "bonfire", 405)
	save("POST", origin, ui.token, "", 400)
	save("POST", origin, ui.token, "../index.html", 400)
	save("POST", origin, ui.token, strings.Repeat("x", 17), 400)
	check("carbon")
	save("POST", origin, ui.token, "bonfire", 204)
	save("POST", origin, ui.token, "bonfire", 204)
	check("bonfire")
	ui = launch("127.0.0.1:8002", "")
	check("bonfire")
	if err := ui.chooseAppearance("wrong"); err == nil {
		t.Fatal("accepted an unknown appearance")
	}
	ui.appearancePath = t.TempDir()
	save("POST", "http://"+ui.address, ui.token, "carbon", 500)
	check("bonfire")
	ui = launch("127.0.0.1:8003", "carbon")
	check("carbon")
	ui = launch("127.0.0.1:8004", "")
	check("carbon")
}
