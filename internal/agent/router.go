package agent

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/engine"
	"github.com/kodykebab/firekeeper/internal/agent/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/mdns"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/router"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// routes connects the router of the cluster with the workloads of this node, and runs the router on one node.
type routes struct {
	// address is empty, unless this node runs the router.
	address string
	// listeners and published come from the options PublicListeners and PublicAddresses.
	listeners map[uint16]string
	published func(context.Context) ([]string, error)
	// lastPublished stays while tailscaled gives no answer.
	lastPublished []string
	// publicSocket is the option PublicSocket.
	publicSocket string
	// tokenFile holds the token for cloudflared, which runs as its own service.
	tokenFile string
	router    *router.Router
	// names is nil on a node that announces no names.
	names  *mdns.Responder
	key    identity.Key
	store  *store.Store
	engine *engine.Engine
	log    *slog.Logger
	// sendWake is the option SendWake.
	sendWake func(context.Context, model.NetworkCard) error
}

func newRoutes(options Options, key identity.Key, database *store.Store, engine *engine.Engine) (*routes, error) {
	r := &routes{
		address: options.Router, listeners: options.PublicListeners, published: options.PublicAddresses,
		publicSocket: options.PublicSocket, tokenFile: filepath.Join(options.Directory, "tunnel-token"),
		key: key, store: database, engine: engine, log: options.Log, sendWake: options.SendWake,
	}
	if r.address == "" {
		return r, nil
	}
	listen, err := netip.ParseAddrPort(r.address)
	if err != nil {
		return nil, err
	}
	r.router = router.New(r.dial, r.log)
	if listen.Addr().Is4() && !listen.Addr().IsLoopback() {
		r.names = mdns.New(listen.Addr(), r.log)
	}
	return r, nil
}

// publicAddresses returns where the internet reaches the router. It runs before and during each session.
func (r *routes) publicAddresses(ctx context.Context) []string {
	if r.router == nil || r.published == nil {
		return nil
	}
	addresses, err := r.published(ctx)
	if err != nil {
		r.log.Error("the public addresses are not known", "error", err)
		return r.lastPublished
	}
	r.lastPublished = addresses
	return addresses
}

func (r *routes) save(ctx context.Context, message *pb.Routing) error {
	routing := wire.ToRouting(message)
	if err := r.store.SaveRouting(ctx, routing); err != nil {
		return err
	}
	r.use(routing)
	return nil
}

func (r *routes) use(routing model.Routing) {
	if err := r.saveToken(routing.TunnelToken); err != nil {
		r.log.Error("the token for cloudflared cannot be saved", "error", err)
	}
	if r.router == nil {
		return
	}
	r.router.SetTargets(routing.Targets)
	if r.names == nil {
		return
	}
	var names []string
	for _, target := range routing.Targets {
		if (model.Route{Host: target.Host}).IsLocal() {
			names = append(names, target.Host)
		}
	}
	r.names.SetNames(names)
}

// saveToken writes only a new token, because each change restarts cloudflared.
func (r *routes) saveToken(token string) error {
	if token == "" {
		if err := os.Remove(r.tokenFile); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if saved, err := os.ReadFile(r.tokenFile); err == nil && string(saved) == token {
		return nil
	}
	if err := os.WriteFile(r.tokenFile+".new", []byte(token), 0o600); err != nil {
		return err
	}
	return os.Rename(r.tokenFile+".new", r.tokenFile)
}

// serve runs the router with the saved routes, so it also works without the controller.
func (r *routes) serve(ctx context.Context) {
	if r.router == nil {
		return
	}
	routing, err := r.store.Routing(ctx)
	if err != nil {
		r.log.Error("the saved routes cannot be read", "error", err)
	}
	r.use(routing)
	var workers sync.WaitGroup
	defer workers.Wait()
	if r.names != nil {
		workers.Go(func() { r.names.Run(ctx) })
	}
	for port, address := range r.listeners {
		workers.Go(func() { r.keepListening(ctx, address, r.router.Public(port)) })
	}
	if r.publicSocket != "" {
		workers.Go(func() { r.keepListening(ctx, r.publicSocket, r.router.Cloudflare()) })
	}
	r.keepListening(ctx, r.address, r.router)
}

func (r *routes) keepListening(ctx context.Context, address string, handler http.Handler) {
	for ctx.Err() == nil {
		err := r.listen(ctx, address, handler)
		if ctx.Err() != nil {
			return
		}
		r.log.Error("the router does not work", "address", address, "error", err)
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

func (r *routes) listen(ctx context.Context, address string, handler http.Handler) error {
	open := transport.Listen
	if filepath.IsAbs(address) {
		open = listenSocket
	}
	listener, err := open(ctx, address)
	if err != nil {
		return err
	}
	server := http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute,
		ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug),
	}
	defer context.AfterFunc(ctx, func() { server.Close() })()
	return server.Serve(listener)
}

// listenSocket opens a socket for the group of the agent. The service of cloudflared is in this group.
func listenSocket(ctx context.Context, path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err // a crash leaves the old socket
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	return listener, nil
}

// dial connects the router to a workload of any node.
func (r *routes) dial(ctx context.Context, target model.RouteTarget) (net.Conn, error) {
	return r.dialPort(ctx, target.WorkloadPlace, 0)
}

// dialPort connects to a port of a workload of any node. Zero is the port of the route.
func (r *routes) dialPort(ctx context.Context, target model.WorkloadPlace, port uint16) (net.Conn, error) {
	if r.key.Public().Equal(target.NodeKey) {
		ctx, cancel := context.WithTimeout(ctx, tunnel.WakeTimeout)
		defer cancel()
		connection, err := r.dialHere(ctx, target.WorkloadID, port)
		if err != nil {
			return nil, errors.Join(router.ErrNotReady, err)
		}
		return connection, nil
	}
	if target.NetworkCard.IsZero() {
		return r.open(ctx, target, port)
	}
	ctx, cancel := context.WithTimeout(ctx, hostWakeTimeout)
	defer cancel()
	go r.keepWaking(ctx, target.NetworkCard)
	for {
		connection, err := r.open(ctx, target, port)
		if err == nil || errors.Is(err, router.ErrNotReady) || ctx.Err() != nil {
			return connection, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (r *routes) dialHere(ctx context.Context, workloadID string, port uint16) (net.Conn, error) {
	if port == 0 {
		return r.engine.DialRoute(ctx, workloadID)
	}
	return r.engine.Dial(ctx, workloadID, port)
}

func (r *routes) open(ctx context.Context, target model.WorkloadPlace, port uint16) (connection net.Conn, err error) {
	node := tunnel.Node{Key: target.NodeKey, Addresses: target.Addresses}
	if port == 0 {
		connection, err = tunnel.OpenRoute(ctx, r.key, node, target.WorkloadID)
	} else {
		connection, err = tunnel.OpenLink(ctx, r.key, node, target.WorkloadID, port)
	}
	if errors.Is(err, tunnel.ErrRefused) {
		return nil, errors.Join(router.ErrNotReady, err)
	}
	return connection, err
}

// accept connects the router of another node to a workload of this node.
func (r *routes) accept(ctx context.Context, key identity.PublicKey, workloadID string) (net.Conn, error) {
	routing, err := r.store.Routing(ctx)
	if err != nil {
		return nil, err
	}
	if len(routing.RouterKey) == 0 || !key.Equal(routing.RouterKey) {
		return nil, errors.New("this key does not belong to the router of the cluster")
	}
	return r.engine.DialRoute(ctx, workloadID)
}
