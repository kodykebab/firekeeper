package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/web"
)

const (
	apiPrefix = "/firekeeper.v1."
	// codeLifetime limits how long a stolen link works.
	codeLifetime = 2 * time.Minute
	// Carbon and the editor add style elements, so styles need the exception.
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; " +
		"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
)

func uiCommand() *cobra.Command {
	var port int
	var quiet bool
	command := &cobra.Command{
		Use: "ui", Short: "Open the web UI in the browser of this computer", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			listener, err := net.Listen("tcp", fmt.Sprint("127.0.0.1:", port))
			if err != nil {
				return err
			}
			ui := newUIServer(listener.Addr().String(), c.connection.Transport, web.Files())
			ui.openShell = c.openShell
			link := "http://" + ui.address + "/#code=" + ui.code
			fmt.Printf("The UI runs until you press Ctrl+C. Open it within %d minutes. The link works once:\n\n  %s\n", int(codeLifetime.Minutes()), link)
			if !quiet {
				openBrowser(command.Context(), link)
			}
			return ui.serve(command.Context(), listener)
		}),
	}
	command.Flags().IntVar(&port, "port", 0, "local port (default: a free one)")
	command.Flags().BoolVar(&quiet, "no-browser", false, "only print the link")
	return command
}

func openBrowser(ctx context.Context, link string) {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	if err := exec.CommandContext(ctx, program, link).Start(); err != nil {
		fmt.Fprintln(os.Stderr, "fk: cannot open a browser:", err)
	}
}

// uiServer serves the UI on this computer and signs its calls with the device key. Its session
// ends with the process.
type uiServer struct {
	address string
	files   fs.FS
	api     http.Handler
	token   string
	// openShell starts a shell for the terminal in the browser.
	openShell func(ctx context.Context, workloadID string, terminal bool, command []string) (*tunnel.Shell, error)

	mutex sync.Mutex
	// code is what the link carries. The first use exchanges it for the token.
	code      string
	codeUntil time.Time
}

func newUIServer(address string, controller http.RoundTripper, files fs.FS) *uiServer {
	target, err := url.Parse(remote.URL)
	if err != nil {
		panic(err) // the URL is a constant
	}
	return &uiServer{
		address: address, files: files, token: rand.Text(), code: rand.Text(), codeUntil: time.Now().Add(codeLifetime),
		api: &httputil.ReverseProxy{
			Transport: controller, FlushInterval: -1,
			Rewrite: func(request *httputil.ProxyRequest) {
				request.SetURL(target)
				request.Out.Header.Del("Authorization")
				request.Out.Header.Del("Origin")
			},
			ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, _ error) {
				http.Error(writer, "the controller is not reachable", http.StatusServiceUnavailable)
			},
		},
	}
}

func (s *uiServer) serve(ctx context.Context, listener net.Listener) error {
	server := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	stop := context.AfterFunc(ctx, func() { server.Close() })
	defer stop()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *uiServer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	// Another website can point its own name at this address. The browser then sends that name.
	if request.Host != s.address {
		http.Error(writer, "wrong host", http.StatusForbidden)
		return
	}
	isAPI := strings.HasPrefix(request.URL.Path, apiPrefix)
	terminalOf, isTerminal := strings.CutPrefix(request.URL.Path, "/terminal/")
	if (isAPI || isTerminal || request.URL.Path == "/session") && request.Header.Get("Origin") != "http://"+s.address {
		http.Error(writer, "wrong origin", http.StatusForbidden)
		return
	}
	switch {
	case request.URL.Path == "/session":
		s.openSession(writer, request)
	case isAPI:
		given := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(given), []byte(s.token)) != 1 {
			http.Error(writer, "the session ended", http.StatusUnauthorized)
			return
		}
		s.api.ServeHTTP(writer, request)
	case isTerminal:
		s.serveTerminal(writer, request, terminalOf)
	default:
		s.serveFile(writer, request)
	}
}

func (s *uiServer) openSession(writer http.ResponseWriter, request *http.Request) {
	var given struct{ Code string }
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<10)).Decode(&given); err != nil {
		http.Error(writer, "a code is required", http.StatusBadRequest)
		return
	}
	s.mutex.Lock()
	valid := s.code != "" && time.Now().Before(s.codeUntil) && subtle.ConstantTimeCompare([]byte(given.Code), []byte(s.code)) == 1
	if valid {
		s.code = ""
	}
	s.mutex.Unlock()
	if !valid {
		http.Error(writer, "the link is used or too old", http.StatusForbidden)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(writer).Encode(map[string]string{"token": s.token})
}

func (s *uiServer) serveFile(writer http.ResponseWriter, request *http.Request) {
	header := writer.Header()
	header.Set("Content-Security-Policy", contentPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	name := strings.TrimPrefix(path.Clean(request.URL.Path), "/")
	if information, err := fs.Stat(s.files, name); err == nil && !information.IsDir() {
		http.ServeFileFS(writer, request, s.files, name)
		return
	}
	// Every other path is a screen of the UI.
	page, err := fs.ReadFile(s.files, "index.html")
	if err != nil {
		http.Error(writer, "this program was built without the UI. Run `npm run build` in web/ first", http.StatusNotFound)
		return
	}
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	writer.Write(page)
}
