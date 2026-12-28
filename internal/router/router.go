// Package router sends the requests of browsers to the workloads with a route.
package router

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	maximumRequests = 1024
	// maximumConnections limits the connections to one workload. More requests wait for a free one.
	maximumConnections = 64
	// idleTimeout is short, because an open connection keeps the workload awake. It is also shorter
	// than in common web servers, so the app does not close a connection that the router just uses.
	idleTimeout = 2 * time.Second
	// pageDelay lets a host that wakes fast answer without a page between.
	pageDelay = 3 * time.Second
	// wakeLimit is how long a page waits for a host. A pause between its requests begins a new wait.
	wakeLimit = 90 * time.Second
	wakePause = 30 * time.Second
)

// ErrNotReady means that the node answers, but the workload does not.
var ErrNotReady = errors.New("the workload is not ready")

var (
	errPrivate = errors.New("the workload is private now")
	errWaking  = errors.New("the host wakes")
)

// Dial connects to the port of a route.
type Dial func(context.Context, model.RouteTarget) (net.Conn, error)

// Router is the HTTP handler for all routes.
type Router struct {
	dial Dial
	log  *slog.Logger
	// Strangers from the internet must not use up the requests of the home, so each side has its own limit.
	requests, publicRequests chan struct{}

	mutex    sync.RWMutex
	backends map[entry]*backend
}

// entry is what chooses the workload. Exactly one field is set. At home it is the host name. In the internet it is the
// port of Tailscale Funnel or the host name in Cloudflare.
type entry struct {
	host       string
	publicPort uint16
	publicHost string
}

type backend struct {
	target model.RouteTarget
	// open ends when the internet loses this workload. A new address of its node changes nothing.
	open      context.Context
	close     context.CancelFunc
	transport *http.Transport
	proxy     *httputil.ReverseProxy

	mutex                    sync.Mutex
	waitingSince, waitedLast time.Time
}

// New returns a router without routes.
func New(dial Dial, log *slog.Logger) *Router {
	return &Router{dial: dial, log: log, requests: make(chan struct{}, maximumRequests), publicRequests: make(chan struct{}, maximumRequests)}
}

// SetTargets replaces the routes. It ends the open connections of strangers to a workload that is private now. At home, open
// requests of a removed route continue.
func (r *Router) SetTargets(targets []model.RouteTarget) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	backends := map[entry]*backend{}
	use := func(entry entry, target model.RouteTarget) {
		old := r.backends[entry]
		if old != nil && reflect.DeepEqual(old.target, target) {
			backends[entry] = old
			return
		}
		backends[entry] = r.newBackend(target, entry.host == "")
		if old != nil && old.target.WorkloadID == target.WorkloadID {
			backends[entry].open, backends[entry].close = old.open, old.close
		}
	}
	for _, target := range targets {
		use(entry{host: target.Host}, target)
		if target.PublicPort != 0 {
			use(entry{publicPort: target.PublicPort}, target)
		}
		if target.PublicHost != "" {
			use(entry{publicHost: target.PublicHost}, target)
		}
	}
	for entry, old := range r.backends {
		if backends[entry] == old {
			continue
		}
		old.transport.CloseIdleConnections()
		if entry.host == "" && (backends[entry] == nil || backends[entry].open != old.open) {
			old.close()
		}
	}
	r.backends = backends
}

// ServeHTTP answers the browsers at home.
func (r *Router) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	r.serve(writer, request, entry{host: hostName(request)}, r.requests)
}

// Public returns the handler for a port in the internet. It ignores the host name, because a stranger could write the
// name of a private workload there.
func (r *Router) Public(port uint16) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		r.serve(writer, request, entry{publicPort: port}, r.publicRequests)
	})
}

// Cloudflare returns the handler for the requests of cloudflared. It knows only public names, because a stranger who takes
// over the Cloudflare account could write the name of a private workload there.
func (r *Router) Cloudflare() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		host := hostName(request)
		if request.Header.Get("X-Forwarded-Proto") == "http" {
			http.Redirect(writer, request, "https://"+host+request.URL.RequestURI(), http.StatusPermanentRedirect)
			return
		}
		request = request.Clone(request.Context())
		// Cloudflare keeps the addresses that a visitor wrote in X-Forwarded-For, but not in this header.
		request.Header.Set("X-Forwarded-For", request.Header.Get("Cf-Connecting-Ip"))
		request.Header.Set("X-Forwarded-Proto", "https")
		r.serve(writer, request, entry{publicHost: host}, r.publicRequests)
	})
}

func hostName(request *http.Request) string {
	host := request.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (r *Router) serve(writer http.ResponseWriter, request *http.Request, entry entry, requests chan struct{}) {
	select {
	case requests <- struct{}{}:
		defer func() { <-requests }()
	default:
		showPage(writer, http.StatusServiceUnavailable, "Too many requests", "The router has too many open requests. Try again in a moment.")
		return
	}
	r.mutex.RLock()
	backend := r.backends[entry]
	r.mutex.RUnlock()
	if backend == nil {
		showNothing(writer)
		return
	}
	ctx, cancel := context.WithCancelCause(request.Context())
	defer cancel(nil)
	defer context.AfterFunc(backend.open, func() { cancel(errPrivate) })()
	proxied := request.WithContext(ctx)
	if !backend.target.NetworkCard.IsZero() && wantsPage(request) {
		timer := time.AfterFunc(pageDelay, func() { cancel(errWaking) })
		defer timer.Stop()
		proxied = request.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { timer.Stop() }}))
	}
	backend.proxy.ServeHTTP(writer, proxied)
}

// wantsPage tells a person who opens a page from a program, which could not use another page than the one it asked for.
func wantsPage(request *http.Request) bool {
	return request.Method == http.MethodGet && request.Header.Get("Upgrade") == "" && strings.Contains(request.Header.Get("Accept"), "text/html")
}

func (r *Router) newBackend(target model.RouteTarget, public bool) *backend {
	name := target.Host
	if public {
		name = "This app" // the name at home is not for strangers
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			connection, err := r.dial(ctx, target)
			if err != nil {
				return nil, &dialError{err}
			}
			return connection, nil
		},
		MaxConnsPerHost: maximumConnections, MaxIdleConnsPerHost: maximumConnections, IdleConnTimeout: idleTimeout,
		// The browser and the app agree about compression.
		DisableCompression: true,
	}
	open, end := context.WithCancel(context.Background())
	created := &backend{target: target, open: open, close: end, transport: transport}
	created.proxy = &httputil.ReverseProxy{
		Transport: transport, ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug),
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.URL.Scheme, request.Out.URL.Host = "http", target.Host
			request.Out.Host = request.In.Host
			request.SetXForwarded()
			if public {
				// Only tailscaled and cloudflared connect here. These headers have no text of the visitor.
				for _, header := range []string{"X-Forwarded-For", "X-Forwarded-Proto"} {
					request.Out.Header[header] = request.In.Header[header]
				}
			}
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			switch context.Cause(request.Context()) {
			case errPrivate:
				showNothing(writer)
				return
			case errWaking:
				created.showWaking(writer, name)
				return
			}
			if request.Context().Err() != nil {
				return // the visitor is gone
			}
			level := slog.LevelWarn
			if public {
				level = slog.LevelDebug // strangers must not fill the log
			}
			r.log.Log(request.Context(), level, "a request failed", "host", target.Host, "error", err)
			fail(writer, request, name, err)
		},
	}
	return created
}

// wakes reports whether the host still has time to wake.
func (b *backend) wakes() bool {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	now := time.Now()
	if now.Sub(b.waitedLast) > wakePause {
		b.waitingSince = now
	}
	b.waitedLast = now
	if now.Sub(b.waitingSince) < wakeLimit {
		return true
	}
	b.waitedLast = time.Time{} // the next request tries again
	return false
}

// showWaking lets the browser ask again, while the connection that wakes the host continues.
func (b *backend) showWaking(writer http.ResponseWriter, name string) {
	if !b.wakes() {
		showPage(writer, http.StatusServiceUnavailable, name+" did not wake up", "The app does not answer. Load the page again to try once more.")
		return
	}
	writer.Header().Set("Retry-After", "5")
	// With the header Refresh, a browser does not load an address with a fragment (#) again.
	showPage(writer, http.StatusServiceUnavailable, name+" is waking up", "The app or its computer was asleep. It opens here as soon as it answers.<script>setTimeout(() => location.reload(), 1000)</script>")
}

// dialError tells a missing connection from an app that failed during a request.
type dialError struct{ error }

func (e *dialError) Unwrap() error { return e.error }

func fail(writer http.ResponseWriter, request *http.Request, name string, err error) {
	var unconnected *dialError
	switch {
	case errors.Is(err, ErrNotReady):
		writer.Header().Set("Retry-After", "5")
		showPage(writer, http.StatusServiceUnavailable, name+" is not ready", "The app is stopped, or it needs more time to start.")
	case errors.As(err, &unconnected):
		writer.Header().Set("Retry-After", "30")
		showPage(writer, http.StatusServiceUnavailable, name+" is not reachable", "The computer that runs the app does not answer.")
	default:
		showPage(writer, http.StatusBadGateway, name+" gave no answer", "The app ended the connection before its answer was complete.")
	}
}

func showNothing(writer http.ResponseWriter) {
	showPage(writer, http.StatusNotFound, "Nothing here", "No app of this cluster uses this address.")
}

// showPage needs no escaping, because a host name of a route has only letters, digits, dots and hyphens.
func showPage(writer http.ResponseWriter, status int, title, text string) {
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	io.WriteString(writer, `<!doctype html>
<html lang="en">
<meta name="viewport" content="width=device-width">
<title>`+title+`</title>
<style>
body { font: 16px/1.5 system-ui, sans-serif; max-width: 32rem; margin: 20vh auto; padding: 0 1.5rem; color-scheme: light dark }
h1 { font-size: 1.5rem; line-height: 1.25 }
</style>
<h1>`+title+`</h1>
<p>`+text+`</p>
</html>
`)
}
