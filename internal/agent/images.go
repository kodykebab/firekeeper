package agent

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/registry"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

var errNoRegistry = errors.New("no node keeps images. Set `images` in the agent.yaml of one node")

// images offers the images of the cluster to the runtime of this host.
type images struct {
	// directory is empty, unless this node keeps the images.
	directory string
	// kept is nil while the directory cannot be used.
	kept     atomic.Pointer[registry.Store]
	loopback runtime.Registry
	key      identity.Key
	store    *store.Store
	log      *slog.Logger
	remote   http.Handler
}

func newImages(options Options, key identity.Key, database *store.Store) *images {
	i := &images{directory: options.ImageDirectory, loopback: options.Registry, key: key, store: database, log: options.Log}
	i.remote = &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.URL.Scheme, request.Out.URL.Host = "http", "images"
			// The password protects only the loopback address.
			request.Out.Header.Del("Authorization")
		},
		Transport: &http.Transport{DialContext: i.dial, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			i.log.Warn("the images are not reachable", "error", err)
			http.Error(writer, err.Error(), http.StatusBadGateway)
		},
	}
	return i
}

func (i *images) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	registry, err := i.store.ImageRegistry(ctx)
	if err != nil {
		return nil, err
	}
	if len(registry.NodeKey) == 0 {
		return nil, errNoRegistry
	}
	return tunnel.OpenRegistry(ctx, i.key, tunnel.Node{Key: registry.NodeKey, Addresses: registry.Addresses})
}

// open reports whether this node can keep the images. It runs before each session, because a disk can appear later.
func (i *images) open() bool {
	if i.directory == "" || i.kept.Load() != nil {
		return i.kept.Load() != nil
	}
	kept, err := registry.Open(i.directory)
	if err != nil {
		i.log.Error("this node cannot keep images", "error", err)
		return false
	}
	i.kept.Store(kept)
	return true
}

// serve listens for the runtime of this host until the context ends.
func (i *images) serve(ctx context.Context) {
	for ctx.Err() == nil {
		err := i.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		i.log.Error("this node cannot build or pull apps", "error", err)
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

func (i *images) listen(ctx context.Context) error {
	listener, err := transport.Listen(ctx, i.loopback.Address)
	if err != nil {
		return err
	}
	server := http.Server{Handler: i, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	defer context.AfterFunc(ctx, func() { server.Close() })()
	return server.Serve(listener)
}

// ServeHTTP answers the runtime. Other users of the host do not know the password.
func (i *images) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	_, password, _ := request.BasicAuth()
	if subtle.ConstantTimeCompare([]byte(password), []byte(i.loopback.Password)) != 1 {
		writer.Header().Set("WWW-Authenticate", `Basic realm="firekeeper"`)
		http.Error(writer, "only the agent of this node can use these images", http.StatusUnauthorized)
		return
	}
	if kept := i.kept.Load(); kept != nil {
		kept.ServeHTTP(writer, request)
		return
	}
	i.remote.ServeHTTP(writer, request)
}

// forNode returns the images for another node of the cluster.
func (i *images) forNode(node identity.PublicKey) (http.Handler, error) {
	kept := i.kept.Load()
	if kept == nil {
		return nil, errors.New("this node keeps no images")
	}
	registry, err := i.store.ImageRegistry(context.Background())
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(registry.AllowedNodeKeys, func(key []byte) bool { return node.Equal(key) }) {
		return nil, errors.New("this key belongs to no node of the cluster")
	}
	return kept, nil
}

// clean deletes what the controller no longer needs. Only a new list allows it, never a saved one.
func (i *images) clean(needed []string) {
	if kept := i.kept.Load(); kept != nil {
		if err := kept.Clean(needed, time.Now()); err != nil {
			i.log.Error("cannot delete old images", "error", err)
		}
	}
}
