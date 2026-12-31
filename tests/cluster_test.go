package tests

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"filippo.io/age"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/controller"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// cluster is a controller with real listeners and one admin device.
type cluster struct {
	*testing.T
	servers       context.Context
	configuration controller.Configuration
	tailnet       *fakeTailnet
	cloudflareURL string
	controllerKey identity.PublicKey
	recovery      *age.X25519Identity
	stop          func()
	admin         device
	// log replaces the default log.
	log *slog.Logger
	// vms is the libvirt of every node, or nil.
	vms runtime.VMs
	// lastID is the workload that the test looked at last.
	lastID string
}

// device calls the API with its own key.
type device struct {
	key  identity.Key
	http *http.Client
}

func (d device) stacks() pbconnect.StackServiceClient {
	return pbconnect.NewStackServiceClient(d.http, remote.URL)
}

func (d device) workloads() pbconnect.WorkloadServiceClient {
	return pbconnect.NewWorkloadServiceClient(d.http, remote.URL)
}

func (d device) nodes() pbconnect.NodeServiceClient {
	return pbconnect.NewNodeServiceClient(d.http, remote.URL)
}

func (d device) jobs() pbconnect.JobServiceClient {
	return pbconnect.NewJobServiceClient(d.http, remote.URL)
}

func (d device) identities() pbconnect.IdentityServiceClient {
	return pbconnect.NewIdentityServiceClient(d.http, remote.URL)
}

func newCluster(t *testing.T) *cluster {
	t.Helper()
	c := &cluster{T: t, servers: context.Background()}
	c.tailnet = &fakeTailnet{api: c.reserveAddress()}
	c.configuration = controller.Configuration{Directory: filepath.Join(t.TempDir(), "controller"), Listen: []string{c.reserveAddress()}}
	key := newKey(t)
	var err error
	if c.recovery, err = age.GenerateX25519Identity(); err != nil {
		t.Fatal(err)
	}
	owner := controller.Device{Name: "mac", Key: key.Public()}
	if c.controllerKey, err = controller.Initialize(c.configuration.Directory, c.recovery.Recipient(), owner); err != nil {
		t.Fatal(err)
	}
	c.admin = c.device(key)
	c.startController()
	t.Cleanup(func() { c.stop() })
	return c
}

// Controllers and subprocesses restart on the same address. Keep ports out of the
// default ephemeral ranges on Linux and macOS, and avoid reuse across test clusters.
var firstTestPort = rand.Uint32()
var nextTestPort atomic.Uint32

func (c *cluster) reserveAddress() string {
	c.Helper()
	var listener *net.TCPListener
	var err error
	for range 64 {
		port := 16384 + int((firstTestPort+nextTestPort.Add(1))%16384)
		listener, err = net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	if err != nil {
		c.Fatal(err)
	}
	var release func()
	c.servers, release = transport.WithListener(c.servers, listener)
	c.Cleanup(release)
	return listener.Addr().String()
}

func newKey(t *testing.T) identity.Key {
	t.Helper()
	key, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (c *cluster) device(key identity.Key) device {
	c.Helper()
	client, err := remote.Controller{Addresses: c.configuration.Listen, PublicKey: c.controllerKey}.Client(key)
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(client.CloseIdleConnections)
	return device{key, client}
}

func (c *cluster) startController() {
	c.Helper()
	running, err := controller.Open(c.configuration, c.tailnet, c.cloudflareURL, c.logger("controller"))
	if err != nil {
		c.Fatal(err)
	}
	ctx, cancel := context.WithCancel(c.servers)
	done := make(chan error, 1)
	go func() { done <- running.Run(ctx) }()
	c.stop = func() {
		cancel()
		if err := errors.Join(<-done, running.Close()); err != nil {
			c.Error(err)
		}
		c.stop = func() {}
	}
	security, err := c.admin.key.ClientTLS(c.controllerKey)
	if err != nil {
		c.Fatal(err)
	}
	c.waitFor("the controller accepts TLS", func() bool {
		// A reserved socket already accepts TCP connections before the controller starts.
		connection, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", c.configuration.Listen[0], security)
		if err == nil {
			connection.Close()
		}
		return err == nil
	})
}

// captureLog restarts the controller and collects each log line.
func (c *cluster) captureLog() *collectedLog {
	c.Helper()
	c.stop()
	collected := &collectedLog{}
	c.log = slog.New(slog.NewTextHandler(collected, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c.startController()
	return collected
}

// collectedLog has a lock, because a program can write a last line while the test reads.
type collectedLog struct {
	mutex sync.Mutex
	text  strings.Builder
}

func (l *collectedLog) Write(line []byte) (int, error) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.text.Write(line)
}

func (l *collectedLog) String() string {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.text.String()
}

func (c *cluster) logger(name string) *slog.Logger {
	if c.log != nil {
		return c.log.With("program", name)
	}
	if !testing.Verbose() {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(slog.NewTextHandler(c.Output(), nil)).With("program", name)
}

func change() *pb.Change { return &pb.Change{RequestId: uuid.NewString()} }

// addNode enrolls a node and runs its agent on a fake runtime.
func (c *cluster) addNode(name string, adjust ...func(*agent.Options)) (*fake.Containers, func()) {
	c.Helper()
	directory := filepath.Join(c.TempDir(), name)
	c.enroll(name, directory)
	containers := fake.New()
	return containers, c.startAgent(directory, containers, adjust...)
}

func (c *cluster) enroll(name, directory string) {
	c.Helper()
	invitation, err := c.admin.nodes().Invite(c.Context(), connect.NewRequest(&pb.NodeServiceInviteRequest{Change: change(), Name: name, WithoutApproval: true}))
	if err != nil {
		c.Fatal(err)
	}
	if _, approved, err := agent.Enroll(c.Context(), directory, invitation.Msg.GetToken(), "host"); err != nil || !approved {
		c.Fatalf("enroll: %v, approved %v", err, approved)
	}
}

func (c *cluster) startAgent(directory string, containers runtime.Containers, adjust ...func(*agent.Options)) (stop func()) {
	ctx, cancel := context.WithCancel(c.servers)
	done := make(chan error, 1)
	options := agent.Options{
		Directory: directory, Log: c.logger("agent"), Host: agent.Host{MemoryBytes: 8 << 30},
		NewContainers: func(string) (runtime.Containers, error) { return containers, nil }, VMs: c.vms,
		CheckVolume: func(model.Volume) string { return "" },
		Listen:      func(context.Context) ([]string, error) { return []string{"127.0.0.1:0"}, nil },
		Registry:    runtime.Registry{Address: "127.0.0.1:0", Password: "test"},
		NetworkCard: func() (model.NetworkCard, error) {
			return model.NetworkCard{}, errors.New("this host has no network card")
		},
	}
	for _, change := range adjust {
		change(&options)
	}
	go func() { done <- agent.Run(ctx, options) }()
	stop = func() {
		cancel()
		if err := <-done; err != nil {
			c.Error(err)
		}
		done <- nil
	}
	c.Cleanup(stop)
	return stop
}

func manifestOf(stack, node, image string) string {
	return "apiVersion: firekeeper/v1\nkind: Stack\nname: " + stack + "\nnode: " + node +
		"\nworkloads:\n  web:\n    container: { image: " + image + ", memory: 64Mi }\n"
}

func (c *cluster) apply(from device, text string) (*pb.ApplyResponse, error) {
	c.Helper()
	plan, err := from.stacks().Plan(c.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: text}))
	if err != nil {
		return nil, err
	}
	revisions := map[string]uint64{}
	for _, stack := range plan.Msg.GetStacks() {
		revisions[stack.GetStack()] = stack.GetRevision()
	}
	response, err := from.stacks().Apply(c.Context(), connect.NewRequest(&pb.ApplyRequest{Change: change(), Manifest: text, Revisions: revisions}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (c *cluster) workload(stack string) *pb.Workload {
	c.Helper()
	response, err := c.admin.stacks().Get(c.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
	if err != nil {
		c.Fatal(err)
	}
	workload := response.Msg.GetStack().GetWorkloads()[0]
	c.lastID = workload.GetId()
	return workload
}

func (c *cluster) waitFor(what string, check func() bool) {
	c.Helper()
	c.waitUntil(what, time.Now().Add(20*time.Second), check)
}

// waitLonger leaves time for a download or for the slow key of a backup.
func (c *cluster) waitLonger(what string, check func() bool) {
	c.Helper()
	c.waitUntil(what, time.Now().Add(70*time.Second), check)
}

func (c *cluster) waitUntil(what string, deadline time.Time, check func() bool) {
	c.Helper()
	for !check() {
		if time.Now().After(deadline) {
			c.Fatalf("timeout: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *cluster) waitForSummary(stack string, want pb.Summary) {
	c.Helper()
	c.waitFor(stack+" is "+want.String(), func() bool { return c.workload(stack).GetSummary() == want })
}

func (c *cluster) waitForNode(name string, want pb.Connectivity) *pb.Node {
	c.Helper()
	var node *pb.Node
	c.waitFor(name+" is "+want.String(), func() bool {
		response, err := c.admin.nodes().Get(c.Context(), connect.NewRequest(&pb.NodeServiceGetRequest{Id: name}))
		if err != nil {
			return false
		}
		node = response.Msg.GetNode()
		return node.GetConnectivity() == want
	})
	return node
}

func wantCode(t *testing.T, what string, err error, code connect.Code) {
	t.Helper()
	if connect.CodeOf(err) != code || err == nil {
		t.Errorf("%s: got %v, want %s", what, err, code)
	}
}

func TestFirstPath(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	applied, err := c.apply(c.admin, manifestOf("notes", "arch", "docker.io/library/web:1"))
	if err != nil || len(applied.GetJobIds()) != 1 || len(applied.GetOfflineNodes()) != 0 {
		t.Fatalf("apply: %v, %v", applied, err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	job, err := c.admin.jobs().Get(t.Context(), connect.NewRequest(&pb.JobServiceGetRequest{Id: applied.GetJobIds()[0]}))
	if err != nil || job.Msg.GetJob().GetState() != pb.JobState_JOB_STATE_SUCCEEDED || job.Msg.GetJob().GetActor() != "mac" {
		t.Errorf("job: %v, %v", job, err)
	}

	// A07: the agent starts a killed container again, also without a controller.
	c.stop()
	id := c.lastID
	firstStart := containers.Of(id)[0].StartedAt
	containers.Crash(id)
	c.waitFor("a second start", func() bool {
		instance := containers.Of(id)[0]
		return instance.State == model.ObservedRunning && instance.StartedAt.After(firstStart)
	})
	c.startController()
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)

	workload := c.workload("notes")
	target := &pb.Target{WorkloadId: workload.GetId(), ExpectedGeneration: workload.GetGeneration()}
	if _, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target}})); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_STOPPED)
	_, err = c.admin.workloads().Start(t.Context(), connect.NewRequest(&pb.StartRequest{Change: change(), Targets: []*pb.Target{target}}))
	wantCode(t, "a start with an old generation", err, connect.CodeAborted)

	// An apply keeps the stopped state, because the manifest does not set it.
	if applied, err = c.apply(c.admin, manifestOf("notes", "arch", "docker.io/library/web:1")); err != nil || len(applied.GetJobIds()) != 0 {
		t.Errorf("the same manifest changed something: %v, %v", applied, err)
	}

	stack, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "notes"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "notes", Revision: stack.Msg.GetStack().GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the stack is gone", func() bool {
		_, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "notes"}))
		return connect.CodeOf(err) == connect.CodeNotFound
	})
	if violations := containers.Violations(); len(violations) > 0 {
		t.Errorf("violations: %s", strings.Join(violations, "\n"))
	}
}
