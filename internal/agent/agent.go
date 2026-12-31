// Package agent keeps the workloads of one node in their saved state and reports to the controller.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/agent/engine"
	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/directory"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/logind"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/snapshot"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// Version is set at build time.
var Version = "development"

const (
	keyFile        = "agent.key"
	controllerFile = "controller.json"
	databaseFile   = "agent.db"

	enrollTimeout     = 30 * time.Second
	maximumRetryDelay = 30 * time.Second
)

// ErrEnrolled means that the directory already belongs to a node.
var ErrEnrolled = errors.New("this node is already enrolled")

// Agent is one running agent.
type Agent struct {
	directoryScan directoryScan
	store         *store.Store
	engine        *engine.Engine
	observer      *observe.Observer
	containers    runtime.Containers
	key           identity.Key
	log           *slog.Logger
	processID     string
	host          Host
	published     chan struct{}
	directory     string
	snapshots     snapshot.Directory
	access        *access
	images        *images
	routes        *routes
	links         *links
	backups       *backups
	calls         *calls
	// building holds a token while a build runs.
	building chan struct{}
	// connectNow gets a value when the controller moved or the host resumed, so the next session does not wait.
	connectNow chan struct{}
	sleeping   chan announcement
	// suspender is nil on a host without logind.
	suspender Suspender
	sendWake  func(context.Context, model.NetworkCard) error
	volumes   *volumes
	// createsVMs is false on a host without libvirt.
	createsVMs bool
	// networkCard is the option NetworkCard.
	networkCard func() (model.NetworkCard, error)
	// heard is the time of the last message of the controller. Only connect uses it.
	heard time.Time
}

// Host describes the machine to the controller.
type Host struct {
	BootID          string
	OperatingSystem string
	MemoryBytes     int64
}

// Enroll uses an invitation and creates the state directory of the node. It returns the
// fingerprint and whether an admin approved the node already.
func Enroll(ctx context.Context, path, tokenText, hostname string) (fingerprint string, approved bool, err error) {
	token, err := identity.ParseToken(tokenText)
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", false, err
	}
	final := filepath.Join(path, databaseFile)
	if _, err := os.Stat(final); err == nil {
		return "", false, ErrEnrolled
	}
	// A lost reply is repeated with the same key, so an existing key must stay.
	key, err := identity.LoadKey(filepath.Join(path, keyFile))
	if errors.Is(err, os.ErrNotExist) {
		key, err = identity.CreateKey(filepath.Join(path, keyFile))
	}
	if err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(ctx, enrollTimeout)
	defer cancel()
	var response *connect.Response[pb.EnrollResponse]
	controller, err := remote.Enroll(ctx, key, token, func(client *http.Client) (err error) {
		response, err = pbconnect.NewAgentServiceClient(client, remote.URL).Enroll(ctx,
			connect.NewRequest(&pb.EnrollRequest{Secret: token.Secret, Hostname: hostname}))
		return err
	})
	if err != nil {
		return "", false, err
	}
	if err := controller.Save(filepath.Join(path, controllerFile)); err != nil {
		return "", false, err
	}
	// The database gets its final name last, so an interrupted run can start again.
	temporary := final + ".new"
	for _, name := range []string{temporary, temporary + "-wal", temporary + "-shm"} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
	}
	database, err := store.Create(temporary, wire.ToAuthority(response.Msg.GetAuthority()))
	if err != nil {
		return "", false, err
	}
	if err := database.Close(); err != nil {
		return "", false, err
	}
	return key.Public().Fingerprint(), response.Msg.GetApproved(), os.Rename(temporary, final)
}

// EnrollmentFingerprint returns an empty fingerprint only before the first enrollment attempt.
func EnrollmentFingerprint(path string) (string, error) {
	_, database := os.Stat(filepath.Join(path, databaseFile))
	key, err := identity.LoadKey(filepath.Join(path, keyFile))
	saved, config := remote.Load(filepath.Join(path, controllerFile))
	if errors.Is(database, os.ErrNotExist) && errors.Is(err, os.ErrNotExist) && errors.Is(config, os.ErrNotExist) {
		return "", nil
	}
	if problem := errors.Join(database, err, config); problem != nil {
		return "", fmt.Errorf("incomplete enrollment: %w. Check the node on the controller before retrying the original invitation", problem)
	}
	if len(saved.Addresses)+len(saved.TailnetAddresses) == 0 || len(saved.PublicKey) != len(key.Public()) {
		return "", errors.New("invalid controller identity in controller.json")
	}
	return key.Public().Fingerprint(), nil
}

// Options are the parts of an agent that depend on the host.
type Options struct {
	Directory     string
	Log           *slog.Logger
	Host          Host
	NewContainers func(authority string) (runtime.Containers, error)
	// VMs is nil on a host without libvirt.
	VMs         runtime.VMs
	CheckVolume func(model.Volume) string
	// Filesystem returns the UUID of the filesystem of a directory.
	Filesystem func(directory string) (string, error)
	// VolumeDirectory is where the agent creates volumes.
	VolumeDirectory string
	StorageClass    string
	Locations       map[string]model.StorageLocation
	// Listen returns the addresses for tunnels.
	Listen func(context.Context) ([]string, error)
	// Observed holds the runtimes with containers to discover.
	Observed []*observe.Runtime
	Domains  observe.Domains // nil without libvirt
	// WatchHost calls the handler before the host sleeps or stops. It ends with the context.
	// Without it, only the age of a scan protects the workloads after a sleep.
	WatchHost func(context.Context, logind.Handler)
	// Suspender is nil on a host that the agent cannot suspend.
	Suspender Suspender
	// NetworkCard returns the card that other hosts can wake.
	NetworkCard func() (model.NetworkCard, error)
	// SendWake sends a packet that wakes the host with this card.
	SendWake func(context.Context, model.NetworkCard) error
	// ImageDirectory is empty on a node that does not keep the images of deployed apps.
	ImageDirectory string
	// Registry is where the runtime of this host finds the images.
	Registry runtime.Registry
	// Router is where the router listens. It is empty on a node without the router.
	Router string
	// PublicListeners holds the loopback address of the router for each public port.
	PublicListeners map[uint16]string
	// PublicAddresses returns the addresses in the internet that lead to these listeners.
	PublicAddresses func(context.Context) ([]string, error)
	// PublicSocket is where cloudflared reaches the router. An empty path turns it off.
	PublicSocket string
}

// Run works until the context ends. Workloads keep running after it.
func Run(ctx context.Context, options Options) error {
	lock, err := directory.Lock(options.Directory)
	if err != nil {
		return err
	}
	defer lock.Close()
	key, err := identity.LoadKey(filepath.Join(options.Directory, keyFile))
	if err != nil {
		return err
	}
	database, err := store.Open(filepath.Join(options.Directory, databaseFile))
	if err != nil {
		return err
	}
	defer database.Close()
	authority, err := database.Authority(ctx)
	if err != nil {
		return err
	}
	containers, err := options.NewContainers(authority.ID)
	if err != nil {
		return err
	}
	volumes := &volumes{store: database, root: options.VolumeDirectory, storageClass: options.StorageClass, locations: options.Locations, check: options.CheckVolume, filesystem: options.Filesystem, inRuntime: containers.HasVolume}
	agent := &Agent{
		volumes: volumes,
		store:   database, containers: containers, key: key, log: options.Log, host: options.Host,
		processID: uuid.NewString(), published: make(chan struct{}, 1), sleeping: make(chan announcement), connectNow: make(chan struct{}, 1),
		directory: options.Directory, snapshots: snapshotDirectory(options.Directory), images: newImages(options, key, database), building: make(chan struct{}, 1),
		suspender: options.Suspender, sendWake: options.SendWake, networkCard: options.NetworkCard, createsVMs: options.VMs != nil,
	}
	agent.engine = engine.New(engine.Options{
		Store: database, Containers: containers, VMs: options.VMs, Log: options.Log, CheckVolume: volumes.problem, Changed: agent.publish, Removed: func() { agent.backups.wake() },
	})
	agent.observer = observe.New(observe.Options{
		Authority: authority.ID, Runtimes: options.Observed, Domains: options.Domains, Managed: agent.managed, MeasureDirectories: agent.measureDirectories, Log: options.Log, Changed: agent.publish,
	})
	agent.calls = newCalls(database, agent.engine.Dial, options.Log, agent.publish)
	// SetController can replace the file while the agent runs.
	controllerKey := func() (identity.PublicKey, error) {
		controller, err := remote.Load(filepath.Join(options.Directory, controllerFile))
		return controller.PublicKey, err
	}
	if agent.routes, err = newRoutes(options, key, database, agent.engine); err != nil {
		return err
	}
	agent.links = newLinks(options, containers, agent.routes, database)
	agent.backups = &backups{
		store: database, engine: agent.engine, containers: containers, key: key, directory: options.Directory, volumeDirectory: options.VolumeDirectory, snapshots: agent.snapshots,
		log: options.Log, checkVolume: volumes.problem, ensureVolume: volumes.ensure, filesystem: options.Filesystem, changed: agent.publish, due: make(chan struct{}, 1), reading: make(chan struct{}, 1),
	}
	if err := agent.backups.resume(ctx); err != nil {
		return err
	}
	server, err := tunnel.NewServer(key, options.Log, tunnel.Handlers{
		Controller: controllerKey, Dial: agent.engine.Dial, Moved: agent.move, Registry: agent.images.forNode, Backup: agent.backups.forNode, Route: agent.routes.accept, Link: agent.links.accept, Awake: agent.engine.Awake, Exec: containers.Exec,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	agent.access = &access{
		Server: server, wanted: options.Listen, log: options.Log, listeners: map[string]net.Listener{},
		serve: func(listener net.Listener) { server.Serve(ctx, listener) },
	}
	defer agent.access.close()
	err = agent.run(ctx, options.WatchHost)
	cancel()
	server.EndShells()
	return err
}

func (a *Agent) run(ctx context.Context, watchHost func(context.Context, logind.Handler)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	workers.Go(func() {
		// No build runs before the first session.
		if err := a.containers.CleanBuilds(ctx); err != nil {
			a.log.Warn("cannot delete what the last build left", "error", err)
		}
		a.connect(ctx)
	})
	workers.Go(func() { a.observer.Run(ctx) })
	workers.Go(func() { a.images.serve(ctx) })
	workers.Go(func() { a.routes.serve(ctx) })
	workers.Go(func() { a.links.run(ctx) })
	workers.Go(func() { a.backups.run(ctx) })
	workers.Go(func() { a.calls.run(ctx) })
	if watchHost != nil {
		workers.Go(func() { watchHost(ctx, &power{Agent: a}) })
	}
	err := a.engine.Run(ctx)
	cancel()
	workers.Wait()
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (a *Agent) publish() {
	select {
	case a.published <- struct{}{}:
	default:
	}
}

// connect keeps one session open. The loss of the controller does not stop the engine.
func (a *Agent) connect(ctx context.Context) {
	delay := time.Second
	for ctx.Err() == nil {
		opened := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(opened) > time.Minute {
			delay = time.Second
		}
		pause := delay/2 + rand.N(delay/2)
		a.log.Warn("the session ended", "error", err, "retry_in", pause.Round(time.Millisecond).String())
		select {
		case <-ctx.Done():
		case <-a.connectNow:
			delay = time.Second
		case <-time.After(pause):
		}
		delay = min(2*delay, maximumRetryDelay)
	}
}

func (a *Agent) session(ctx context.Context) error {
	// SetController can change the file while the agent runs.
	controller, err := remote.Load(filepath.Join(a.directory, controllerFile))
	if err != nil {
		return err
	}
	// A new client for each session never reuses a connection whose peer is gone.
	client, err := controller.Client(a.key)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	service := pbconnect.NewAgentServiceClient(client, remote.URL, connect.WithGRPC(), connect.WithReadMaxBytes(transport.MaximumMessage))
	stream := service.Session(ctx)
	defer func() {
		cancel()
		// Without these calls the HTTP/2 client keeps a cancelled stream open.
		stream.CloseRequest()
		stream.CloseResponse()
	}()
	register, err := a.register(ctx)
	if err != nil {
		return err
	}
	live := &session{Agent: a, stream: stream, received: make(chan *pb.SessionResponse), failed: make(chan error, 1),
		service: service, addresses: register.GetAddresses(), publicAddresses: register.GetPublicAddresses(), logs: map[string]context.CancelFunc{}, logsEnded: make(chan string), fetching: make(chan struct{}, 1),
		sent:  sentObservation{minutes: a.heard.Add(-overlap), wakes: a.heard.Add(-overlap)},
		sleep: hostSleep{suspended: make(chan error, 1)}}
	go live.receive(ctx)
	if err := live.send(&pb.SessionRequest{Message: &pb.SessionRequest_Register{Register: register}}); err != nil {
		return err
	}
	return live.run(ctx)
}

func (a *Agent) register(ctx context.Context) (*pb.Register, error) {
	authority, err := a.store.Authority(ctx)
	if err != nil {
		return nil, err
	}
	intents, err := a.store.Intents(ctx)
	if err != nil {
		return nil, err
	}
	message := &pb.Register{
		ProtocolVersion: protocolVersion, SupportsOpenTests: true, SupportsBeforeDeploy: true, BootId: a.host.BootID, ProcessId: a.processID, Authority: wire.FromAuthority(authority),
		AgentVersion: Version, MemoryBytes: a.host.MemoryBytes, Addresses: a.access.listen(ctx), OperatingSystem: a.host.OperatingSystem,
		Architecture: goruntime.GOARCH, KeepsImages: a.images.open(), RouterAddress: a.routes.address,
		PublicAddresses: a.routes.publicAddresses(ctx), CreatesVms: a.createsVMs,
	}
	if card, err := a.networkCard(); err != nil {
		a.log.Debug("no other host can wake this one", "error", err)
	} else {
		message.NetworkCard = wire.FromNetworkCard(card)
	}
	if filesystem, err := a.volumes.place(); err != nil {
		a.log.Warn("the agent cannot create volumes", "error", err)
	} else {
		message.VolumeDirectory, message.VolumeFilesystem = a.volumes.root, filesystem
	}
	a.registerLocations(message)
	for _, encoded := range intents {
		message.Workloads = append(message.Workloads, &pb.KnownWorkload{WorkloadId: encoded.WorkloadID, Generation: encoded.Generation, Hash: encoded.Hash})
	}
	return message, nil
}

// SetHold changes the maintenance hold of this host, also while the agent runs. The agent reads
// it at its next pass.
func SetHold(ctx context.Context, path string, hold bool) error {
	database, err := store.Open(filepath.Join(path, databaseFile))
	if err != nil {
		return err
	}
	defer database.Close()
	if hold {
		return database.SetHold(ctx, model.ReasonMaintenance, "requested on the host")
	}
	return database.ClearHold(ctx, model.ReasonMaintenance)
}

// move follows a restored controller. The old one has the same key but a lower epoch.
func (a *Agent) move(ctx context.Context, move tunnel.Move) error {
	saved, err := a.store.Authority(ctx)
	if err != nil {
		return err
	}
	if move.Epoch <= saved.Epoch || len(move.Addresses) == 0 {
		return errors.New("the node already follows this controller or a newer one")
	}
	if err := SetController(a.directory, move.Addresses); err != nil {
		return err
	}
	a.log.Info("the controller moved", "addresses", move.Addresses)
	a.reconnect()
	return nil
}

func (a *Agent) reconnect() {
	select {
	case a.connectNow <- struct{}{}:
	default:
	}
}

// SetController changes the addresses of the controller, also while the agent runs. Its key stays.
func SetController(path string, addresses []string) error {
	for _, address := range addresses {
		if _, _, err := net.SplitHostPort(address); err != nil {
			return err
		}
	}
	file := filepath.Join(path, controllerFile)
	controller, err := remote.Load(file)
	if err != nil {
		return err
	}
	controller.Addresses = addresses
	return controller.Save(file)
}
