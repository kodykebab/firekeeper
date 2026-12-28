package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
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
	router        *router.Router
	// names is nil on a node that announces no names.
	names  *mdns.Responder
	key    identity.Key
	store  *store.Store
	engine *engine.Engine
	log    *slog.Logger
}

func newRoutes(options Options, key identity.Key, database *store.Store, engine *engine.Engine) (*routes, error) {
	r := &routes{
		address: options.Router, listeners: options.PublicListeners, published: options.PublicAddresses,
		key: key, store: database, engine: engine, log: options.Log,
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
	routing := model.Routing{RouterKey: message.GetRouterKey()}
	for _, target := range message.GetTargets() {
		routing.Targets = append(routing.Targets, model.RouteTarget{
			Host: target.GetHost(), PublicPort: uint16(target.GetPublicPort()), WorkloadID: target.GetWorkloadId(), NodeKey: target.GetNodeKey(), Addresses: target.GetAddresses(),
		})
	}
	if err := r.store.SaveRouting(ctx, routing); err != nil {
		return err
	}
	r.use(routing)
	return nil
}

func (r *routes) use(routing model.Routing) {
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
	listener, err := transport.Listen(ctx, address)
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

// dial connects the router to a workload of any node.
func (r *routes) dial(ctx context.Context, target model.RouteTarget) (net.Conn, error) {
	if r.key.Public().Equal(target.NodeKey) {
		ctx, cancel := context.WithTimeout(ctx, tunnel.WakeTimeout)
		defer cancel()
		connection, err := r.engine.DialRoute(ctx, target.WorkloadID)
		if err != nil {
			return nil, errors.Join(router.ErrNotReady, err)
		}
		return connection, nil
	}
	connection, err := tunnel.OpenRoute(ctx, r.key, tunnel.Node{Key: target.NodeKey, Addresses: target.Addresses}, target.WorkloadID)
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
