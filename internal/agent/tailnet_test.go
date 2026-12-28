package agent

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestTailscaled covers each state of the Tailscale on a host.
func TestTailscaled(t *testing.T) {
	directory, err := os.MkdirTemp("", "fk") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	socket := filepath.Join(directory, "s")
	if address, err := tailnetAddress(t.Context(), socket); err != nil || address.IsValid() {
		t.Errorf("without Tailscale: %v, %v", address, err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	path, answer := "/localapi/v0/status", ""
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Host != "local-tailscaled.sock" || request.URL.Path != path {
			http.Error(writer, "wrong request", http.StatusForbidden)
			return
		}
		writer.Write([]byte(answer))
	}))
	server.Listener = listener
	server.Start()
	defer server.Close()
	for name, test := range map[string]struct{ answer, want string }{
		"connected":            {`{"BackendState":"Running","TUN":true,"TailscaleIPs":["100.64.0.7","fd7a:115c:a1e0::7"]}`, "100.64.0.7"},
		"signed out":           {`{"BackendState":"NeedsLogin","TUN":true,"TailscaleIPs":["100.64.0.7"]}`, ""},
		"without an interface": {`{"BackendState":"Running","TUN":false,"TailscaleIPs":["100.64.0.7"]}`, ""},
		"starting":             {`{"BackendState":"Starting","TUN":true,"TailscaleIPs":null}`, ""},
	} {
		answer = test.answer
		address, err := tailnetAddress(t.Context(), socket)
		if err != nil || address.IsValid() != (test.want != "") || address.IsValid() && address.String() != test.want {
			t.Errorf("%s: %v, %v", name, address, err)
		}
	}
	answer = "no JSON"
	if _, err := tailnetAddress(t.Context(), socket); err == nil {
		t.Error("a broken answer gives no error")
	}

	path = "/localapi/v0/serve-config"
	const web = `"Web":{"nas.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:7446"}}},"nas.example.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}`
	for name, test := range map[string]struct{ answer, want string }{
		"nothing":                     {`null`, "[]"},
		"only for the tailnet":        {`{` + web + `}`, "[]"},
		"public":                      {`{` + web + `,"AllowFunnel":{"nas.example.ts.net:443":true}}`, "[nas.example.ts.net:443]"},
		"public for another program":  {`{` + web + `,"AllowFunnel":{"nas.example.ts.net:8443":true}}`, "[]"},
		"turned off":                  {`{` + web + `,"AllowFunnel":{"nas.example.ts.net:443":false}}`, "[]"},
		"without a web server behind": {`{"AllowFunnel":{"nas.example.ts.net:443":true}}`, "[]"},
	} {
		answer = test.answer
		if addresses, err := funnelAddresses(t.Context(), socket, PublicListeners); err != nil || fmt.Sprint(addresses) != test.want {
			t.Errorf("%s: %v, %v", name, addresses, err)
		}
	}
}
