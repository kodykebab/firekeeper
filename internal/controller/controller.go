// Package controller commits intent, talks to the agents and serves the API.
package controller

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/catalog"
	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/web"
)

// Version is set at build time.
var Version = "development"

// Controller is the only writer of intent.
type Controller struct {
	configuration Configuration
	store         *store.Store
	key           identity.Key
	secrets       secretBox
	log           *slog.Logger
	fleet         *fleet
	discoveries   discoveries
	metrics       *metricstore.Store
	limits        limits
	snapshots     *snapshotter
	tailnet       Tailnet
	epoch         uint64
	// netBirdAddress is where the controller listens in its NetBird network, or empty.
	netBirdAddress atomic.Value
	// tailnetAddresses is nil until the state of the tailnet is known. It has the address in the NetBird network too.
	tailnetAddresses atomic.Pointer[[]string]
	publicNames      publicNames
	// wakeNow makes the loop wakeHosts look at once.
	wakeNow   chan struct{}
	wakeTests chan store.Node
	// community are the apps of the catalogs in the database.
	community    atomic.Pointer[[]catalog.App]
	imageChecks  chan struct{} // bound simultaneous outbound registry requests
	catalogsLoad sync.Mutex    // keeps an older read from replacing a newer one
	usage        usageCache
	commits      commits
}

// Open loads the state of an initialized controller. cloudflareURL is the address of the API of Cloudflare.
func Open(configuration Configuration, tailnet Tailnet, cloudflareURL string, log *slog.Logger) (*Controller, error) {
	key, err := identity.LoadKey(filepath.Join(configuration.Directory, keyFile))
	if err != nil {
		return nil, err
	}
	secrets, err := loadSecretBox(filepath.Join(configuration.Directory, secretKeyFile))
	if err != nil {
		return nil, err
	}
	snapshots, err := newSnapshotter(configuration.Directory, key)
	if err != nil {
		return nil, err
	}
	database, err := store.Open(filepath.Join(configuration.Directory, databaseFile))
	if err != nil {
		return nil, err
	}
	authority, err := database.Authority(context.Background())
	if err != nil {
		return nil, errors.Join(err, database.Close())
	}
	if configuration.Shell {
		if err := database.Write(context.Background(), actorController, func(tx *store.Tx) error { return tx.AllowShellsAsBefore() }); err != nil {
			return nil, errors.Join(err, database.Close())
		}
	}
	history, err := metricstore.Open(filepath.Join(configuration.Directory, metricsFile), time.Now())
	if err != nil {
		return nil, errors.Join(err, database.Close())
	}
	controller := &Controller{
		imageChecks: make(chan struct{}, 4), configuration: configuration, store: database, key: key, secrets: secrets, log: log, fleet: newFleet(),
		snapshots: snapshots, tailnet: tailnet, epoch: authority.Epoch, metrics: history,
		publicNames: publicNames{url: cloudflareURL}, wakeNow: make(chan struct{}, 1), wakeTests: make(chan store.Node, 1),
		commits: commits{now: make(chan struct{}, 1)},
	}
	if err := errors.Join(controller.recallSleep(), controller.loadCatalogs(context.Background())); err != nil {
		return nil, errors.Join(err, controller.Close())
	}
	return controller, nil
}

// recallSleep keeps a host that sleeps from looking lost after a restart.
func (c *Controller) recallSleep() error {
	return c.store.Read(context.Background(), func(tx *store.Tx) error {
		nodes, err := tx.Nodes()
		if err != nil {
			return err
		}
		for _, node := range nodes {
			at, err := tx.AnnouncedSleep(node.Name)
			if err != nil {
				return err
			}
			if !at.IsZero() {
				c.fleet.recallSleep(node.ID, at)
			}
		}
		return nil
	})
}

// Close closes the databases.
func (c *Controller) Close() error { return errors.Join(c.metrics.Close(), c.store.Close()) }

// Run serves the API until the context ends.
func (c *Controller) Run(parent context.Context) error {
	security, err := c.key.ServerTLS()
	if err != nil {
		return err
	}
	api := c.api()
	server := transport.NewServer(withPeerKey(api), security)
	// Cancel requests together before closing individual agent connections. Otherwise
	// a deploy can record an agent failure during controller shutdown.
	server.BaseContext = func(net.Listener) context.Context { return parent }
	server.ErrorLog = slog.NewLogLogger(c.log.Handler(), slog.LevelDebug)
	stopped := make(chan error, len(c.configuration.Listen))
	for _, address := range c.configuration.Listen {
		listener, err := transport.Listen(parent, address)
		if err != nil {
			return errors.Join(err, server.Close())
		}
		c.log.Info("listening", "address", listener.Addr().String())
		go func() { stopped <- server.ServeTLS(listener, "", "") }()
	}
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	workers.Go(func() { c.monitor(ctx) })
	workers.Go(func() { c.keepSnapshots(ctx) })
	workers.Go(func() { c.announceMove(ctx) })
	workers.Go(func() { c.saveMetrics(ctx) })
	workers.Go(func() {
		c.tailnet.Run(ctx, newBrowserServer(c, api, web.Files()), fromTailnet(withPeerKey(api)), security)
	})
	workers.Go(func() { c.watchTailnet(ctx) })
	workers.Go(func() { c.serveNetBird(ctx, server) })
	workers.Go(func() { c.keepPublicNames(ctx) })
	workers.Go(func() { c.sendMessages(ctx) })
	workers.Go(func() { c.wakeHosts(ctx) })
	workers.Go(func() { c.runWakeTests(ctx) })
	workers.Go(func() { c.runProcedures(ctx) })
	workers.Go(func() { c.refreshCatalogs(ctx) })
	workers.Go(func() { c.followRepositories(ctx) })
	workers.Go(func() { c.sendCommitStatuses(ctx) })
	// Nothing writes into the directory after Run returns.
	defer workers.Wait()
	defer cancel()
	select {
	case <-ctx.Done():
		// Sessions never end by themselves, so a graceful shutdown would wait forever.
		return server.Close()
	case err := <-stopped:
		return errors.Join(err, server.Close())
	}
}

func (c *Controller) api() http.Handler {
	options := []connect.HandlerOption{
		connect.WithInterceptors(guard{c}), connect.WithReadMaxBytes(transport.MaximumMessage),
		connect.WithRecover(func(_ context.Context, spec connect.Spec, _ http.Header, reason any) error {
			c.log.Error("a call panicked", "procedure", spec.Procedure, "reason", reason)
			return connect.NewError(connect.CodeInternal, errInternal)
		}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+remote.PrometheusPath, guard{c}.servePrometheus)
	mux.Handle(pbconnect.NewAgentServiceHandler(agentService{Controller: c}, options...))
	mux.Handle(pbconnect.NewStackServiceHandler(stackService{c}, options...))
	mux.Handle(pbconnect.NewCatalogServiceHandler(catalogService{c}, options...))
	mux.Handle(pbconnect.NewWorkloadServiceHandler(workloadService{Controller: c}, options...))
	mux.Handle(pbconnect.NewDeployServiceHandler(deployService{c}, options...))
	mux.Handle(pbconnect.NewJobServiceHandler(jobService{c}, options...))
	mux.Handle(pbconnect.NewEventServiceHandler(eventService{c}, options...))
	mux.Handle(pbconnect.NewNodeServiceHandler(nodeService{Controller: c}, options...))
	mux.Handle(pbconnect.NewDiscoveryServiceHandler(discoveryService{c}, options...))
	mux.Handle(pbconnect.NewMetricsServiceHandler(metricsService{c}, options...))
	mux.Handle(pbconnect.NewIdentityServiceHandler(identityService{Controller: c}, options...))
	mux.Handle(pbconnect.NewAccessServiceHandler(accessService{c}, options...))
	mux.Handle(pbconnect.NewSecretServiceHandler(secretService{c}, options...))
	mux.Handle(pbconnect.NewBackupServiceHandler(backupService{c}, options...))
	mux.Handle(pbconnect.NewTailnetServiceHandler(tailnetService{c}, options...))
	mux.Handle(pbconnect.NewCloudflareServiceHandler(cloudflareService{c}, options...))
	mux.Handle(pbconnect.NewGitHubServiceHandler(gitHubService{c}, options...))
	mux.Handle(pbconnect.NewChannelServiceHandler(channelService{c}, options...))
	return mux
}

// monitor reports nodes that become silent and deletes old history.
func (c *Controller) monitor(ctx context.Context) {
	lost := map[string]bool{}
	reported := map[string]string{} // the stacks with an old backup
	check := time.NewTicker(5 * time.Second)
	defer check.Stop()
	trim := time.NewTicker(time.Hour)
	defer trim.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-trim.C:
			if err := c.store.Write(ctx, actorController, (*store.Tx).Trim); err != nil {
				c.log.Error("cannot delete old history", "error", err)
			}
			stale, err := c.staleBackups(ctx)
			if err != nil {
				c.log.Error("cannot check the age of the backups", "error", err)
				continue
			}
			for stack, nodeID := range stale {
				if _, known := reported[stack]; !known {
					c.nodeEvent(ctx, nodeID, store.Event{Kind: "backup.old", Severity: store.SeverityError, Stack: stack, Message: "the newest backup is older than two days"})
				}
			}
			reported = stale
		case <-check.C:
			for nodeID, silent := range c.fleet.silent() {
				if silent && !lost[nodeID] {
					c.nodeEvent(ctx, nodeID, store.Event{Kind: "node.lost", Severity: store.SeverityWarning, Message: "the node does not answer"})
				}
				lost[nodeID] = silent
			}
			c.fleet.ring()
		}
	}
}

// nodeEvent saves an event about a node. A failure only reaches the log.
func (c *Controller) nodeEvent(ctx context.Context, nodeID string, event store.Event) {
	err := c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		node, err := tx.Node(nodeID)
		if err != nil {
			return err
		}
		event.Node = node.Name
		return tx.AddEvent(event)
	})
	if err != nil && ctx.Err() == nil {
		c.log.Error("cannot save an event", "kind", event.Kind, "error", err)
	}
	c.fleet.ring()
}

// addresses returns where agents and devices reach this controller.
func (c *Controller) addresses() []string {
	addresses := c.configuration.Addresses
	if len(addresses) == 0 {
		addresses = c.configuration.Listen
	}
	if inTailnet := c.tailnetAddresses.Load(); inTailnet != nil {
		return slices.Concat(addresses, *inTailnet)
	}
	return slices.Clone(addresses)
}
