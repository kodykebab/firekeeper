// Package router sends the requests of browsers to the workloads with a route.
package router

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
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
)

// ErrNotReady means that the node answers, but the workload does not.
var ErrNotReady = errors.New("the workload is not ready")

// Dial connects to the port of a route.
type Dial func(context.Context, model.RouteTarget) (net.Conn, error)

// Router is the HTTP handler for all routes.
type Router struct {
	dial     Dial
	log      *slog.Logger
	requests chan struct{}

	mutex sync.RWMutex
	hosts map[string]*backend
}

type backend struct {
	target    model.RouteTarget
	transport *http.Transport
	proxy     *httputil.ReverseProxy
}

// New returns a router without routes.
func New(dial Dial, log *slog.Logger) *Router {
	return &Router{dial: dial, log: log, requests: make(chan struct{}, maximumRequests)}
}

// SetTargets replaces the routes. Open requests of a removed route continue.
func (r *Router) SetTargets(targets []model.RouteTarget) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	hosts := map[string]*backend{}
	for _, target := range targets {
		if old := r.hosts[target.Host]; old != nil && reflect.DeepEqual(old.target, target) {
			hosts[target.Host] = old
		} else {
			hosts[target.Host] = r.newBackend(target)
		}
	}
	for host, old := range r.hosts {
		if hosts[host] != old {
			old.transport.CloseIdleConnections()
		}
	}
	r.hosts = hosts
}

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	select {
	case r.requests <- struct{}{}:
		defer func() { <-r.requests }()
	default:
		showPage(writer, http.StatusServiceUnavailable, "Too many requests", "The router has too many open requests. Try again in a moment.")
		return
	}
	backend := r.backend(request.Host)
	if backend == nil {
		showPage(writer, http.StatusNotFound, "Nothing here", "No app of this cluster uses this name.")
		return
	}
	backend.proxy.ServeHTTP(writer, request)
}

func (r *Router) backend(host string) *backend {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.hosts[strings.ToLower(strings.TrimSuffix(host, "."))]
}

func (r *Router) newBackend(target model.RouteTarget) *backend {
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
	proxy := &httputil.ReverseProxy{
		Transport: transport, ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug),
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.URL.Scheme, request.Out.URL.Host = "http", target.Host
			request.Out.Host = request.In.Host
			request.SetXForwarded()
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			r.fail(writer, request, target.Host, err)
		},
	}
	return &backend{target: target, transport: transport, proxy: proxy}
}

// dialError tells a missing connection from an app that failed during a request.
type dialError struct{ error }

func (e *dialError) Unwrap() error { return e.error }

func (r *Router) fail(writer http.ResponseWriter, request *http.Request, host string, err error) {
	if request.Context().Err() != nil {
		return // the visitor is gone
	}
	r.log.Warn("a request failed", "host", host, "error", err)
	var unconnected *dialError
	switch {
	case errors.Is(err, ErrNotReady):
		writer.Header().Set("Retry-After", "5")
		showPage(writer, http.StatusServiceUnavailable, host+" is not ready", "The app is stopped, or it needs more time to start.")
	case errors.As(err, &unconnected):
		writer.Header().Set("Retry-After", "30")
		showPage(writer, http.StatusServiceUnavailable, host+" is not reachable", "The computer that runs the app does not answer.")
	default:
		showPage(writer, http.StatusBadGateway, host+" gave no answer", "The app ended the connection before its answer was complete.")
	}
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
