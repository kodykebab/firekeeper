package tests

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/controller"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/logind"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// lan carries the Wake-on-LAN packets between simulated hosts.
type lan struct {
	mutex   sync.Mutex
	hosts   []*simulatedHost
	packets int
}

func (l *lan) send(_ context.Context, card model.NetworkCard) error {
	l.mutex.Lock()
	l.packets++
	hosts := slices.Clone(l.hosts)
	l.mutex.Unlock()
	for _, host := range hosts {
		if host.card.Equal(card) {
			host.wake()
		}
	}
	return nil
}

func (l *lan) sent() int {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.packets
}

// simulatedHost does what logind and the kernel do. The agent process itself keeps running.
type simulatedHost struct {
	card    model.NetworkCard
	started chan struct{} // closes when the agent watches the host

	mutex     sync.Mutex
	handler   logind.Handler
	asleep    bool
	deaf      bool // no packet wakes it
	refusal   error
	obstacles []string
	wakeAt    time.Time
}

func (h *simulatedHost) Obstacles(context.Context) ([]string, error) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.obstacles, nil
}

func (h *simulatedHost) Suspend(_ context.Context, wakeAt time.Time) error {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	if h.refusal != nil {
		return h.refusal
	}
	h.wakeAt = wakeAt
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		h.handler.Sleep(ctx)
		h.set(func() { h.asleep = true })
	}()
	return nil
}

func (h *simulatedHost) Resumed() {}

func (h *simulatedHost) set(change func()) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	change()
}

func (h *simulatedHost) wake() {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	if h.asleep && !h.deaf {
		h.asleep = false
		h.handler.Wake()
	}
}

func (l *lan) add(address byte) (*simulatedHost, func(*agent.Options)) {
	host := &simulatedHost{started: make(chan struct{}), card: model.NetworkCard{
		Address: []byte{2, 0, 0, 0, 0, address}, Network: netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 168, 77, address}), 24),
	}}
	l.mutex.Lock()
	l.hosts = append(l.hosts, host)
	l.mutex.Unlock()
	return host, func(options *agent.Options) {
		options.Suspender, options.SendWake = host, l.send
		options.NetworkCard = func() (model.NetworkCard, error) { return host.card, nil }
		options.WatchHost = func(ctx context.Context, handler logind.Handler) {
			host.set(func() { host.handler = handler })
			close(host.started)
			<-ctx.Done()
		}
	}
}

// sleepyCluster has the node arch, which stays awake, and the node attic, which can sleep.
type sleepyCluster struct {
	*cluster
	lan      *lan
	attic    *simulatedHost
	foreign  *foreignRuntime
	stopArch func()
}

func newSleepyCluster(t *testing.T) (*sleepyCluster, *fake.Containers) {
	t.Helper()
	c := &sleepyCluster{cluster: newCluster(t), lan: &lan{}}
	c.stop()
	c.configuration.SleepTimes = &controller.SleepTimes{MinimumAfter: time.Second, TestPause: time.Second, Wake: 8 * time.Second}
	c.startController()
	_, archOptions := c.lan.add(10)
	_, c.stopArch = c.addNode("arch", archOptions)
	host, atticOptions := c.lan.add(20)
	var runtime *observe.Runtime
	c.attic = host
	c.foreign, runtime = newForeignRuntime(t)
	containers, _ := c.addNode("attic", atticOptions, func(options *agent.Options) { options.Observed = []*observe.Runtime{runtime} })
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	<-host.started
	return c, containers
}

func (c *sleepyCluster) node(name string) *pb.Node {
	c.Helper()
	response, err := c.admin.nodes().Get(c.Context(), connect.NewRequest(&pb.NodeServiceGetRequest{Id: name}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetNode()
}

func (c *sleepyCluster) waitForObstacle(want string) {
	c.Helper()
	c.waitFor("the obstacle "+want, func() bool {
		return strings.Contains(strings.Join(c.node("attic").GetSleep().GetObstacles(), "\n"), want)
	})
}

// TestHostSleep covers what keeps a host awake and what wakes it, with simulated suspends and packets.
func TestHostSleep(t *testing.T) {
	t.Parallel()
	c, containers := newSleepyCluster(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(want string, arguments ...string) {
		t.Helper()
		if output, _ := line.command(arguments...).CombinedOutput(); !strings.Contains(string(output), want) {
			t.Errorf("%q: no %q in %s", arguments, want, output)
		}
	}
	run("no wake test passed", "node", "sleep-after", "attic", "2s")
	run("passed at", "node", "test-wake", "attic", "-y")
	if c.lan.sent() == 0 || time.Until(c.attic.wakeAt) < 2*time.Minute {
		t.Errorf("%d packets, the clock wakes the host at %s", c.lan.sent(), c.attic.wakeAt)
	}
	run("between 1s and", "node", "sleep-after", "attic", "10ms")

	// Each of these keeps the host awake.
	call := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	if _, err := c.apply(c.admin, manifestOf("notes", "attic", "web:1")+fmt.Sprintf("    idle: { freeze_after: 10s }\n    calls: [{ path: /, port: 80, schedule: \"%d %d * * *\" }]\n", call.Minute(), call.Hour())); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	c.attic.set(func() { c.attic.obstacles = []string{"ada is logged in"} })
	run("sleeps when nothing", "node", "sleep-after", "attic", "1s")
	c.waitForObstacle("notes/web is not asleep")
	c.waitForObstacle("ada is logged in")
	c.waitForObstacle("shop-db-1 runs, and Firekeeper does not manage it")
	run("ada is logged in", "node", "show", "attic")
	run("ada is logged in", "resources", "--node", "attic", "--power")
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	run("sleeps when nothing", "node", "sleep-after", "attic", "1s", "--ignore", "shop-db-1")
	c.waitFor("only one obstacle", func() bool {
		return slices.Equal(c.node("attic").GetSleep().GetObstacles(), []string{"ada is logged in"})
	})
	time.Sleep(7 * time.Second) // the agent looks every 5 seconds
	if c.node("attic").GetConnectivity() != pb.Connectivity_CONNECTIVITY_ONLINE {
		t.Fatal("the host sleeps while a person works there")
	}
	c.attic.set(func() { c.attic.obstacles = nil })
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_SLEEPING)
	c.attic.set(func() {
		if !c.attic.wakeAt.Equal(call) {
			t.Errorf("the clock wakes the host at %s, and the next call is at %s", c.attic.wakeAt, call)
		}
	})

	// A new controller remembers the sleep, and nothing wakes the host without a need.
	packets := c.lan.sent()
	run("Asleep", "resources", "--node", "attic", "--power")
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	time.Sleep(6 * time.Second)
	if state := c.node("attic").GetConnectivity(); state != pb.Connectivity_CONNECTIVITY_SLEEPING || c.lan.sent() != packets {
		t.Fatalf("%s after %d packets", state, c.lan.sent()-packets)
	}

	// A connection wakes the host and then the workload.
	id := c.workload("notes").GetId()
	containers.Serve(id, answerWith(id))
	c.attic.set(func() { c.attic.obstacles = []string{"ada is logged in"} })
	tunnel := c.openTunnel(c.admin, id)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForObstacle("a device is connected to a workload")
	run("", "node", "hold", "attic")
	c.waitForObstacle("the node has the hold MAINTENANCE")
	run("", "node", "unhold", "attic")
	tunnel.Close()
	c.attic.set(func() { c.attic.obstacles = nil })
	c.waitLonger("the host sleeps again", func() bool { return c.node("attic").GetConnectivity() == pb.Connectivity_CONNECTIVITY_SLEEPING })

	// So does a change, because the agent must hear of it.
	if _, err := c.apply(c.admin, manifestOf("notes", "attic", "web:2")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)

	// Without a node that can wake it, the host stays awake.
	c.stopArch()
	c.waitForObstacle("no other node that stays awake")
	run("never sleeps", "node", "sleep-after", "attic", "off")
	if sleep := c.node("attic").GetSleep(); sleep.GetAfter() != nil || len(sleep.GetObstacles()) > 0 {
		t.Errorf("%v", sleep)
	}
}

// TestWakeTestFails covers a host that refuses to sleep and one that no packet wakes.
func TestWakeTestFails(t *testing.T) {
	t.Parallel()
	c, _ := newSleepyCluster(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	test := func(want string) {
		t.Helper()
		if output, err := line.command("node", "test-wake", "attic", "-y").CombinedOutput(); err == nil || !strings.Contains(string(output), want) {
			t.Errorf("no %q: %v, %s", want, err, output)
		}
	}
	c.attic.set(func() { c.attic.refusal = errors.New("a program forbids it") })
	test("a program forbids it")
	c.attic.set(func() { c.attic.refusal, c.attic.deaf = nil, true })
	test("no packet woke the host")
	if state := c.node("attic").GetConnectivity(); state == pb.Connectivity_CONNECTIVITY_SLEEPING || state == pb.Connectivity_CONNECTIVITY_ONLINE {
		t.Errorf("a host that did not wake up is %s", state)
	}
	_, err := c.admin.nodes().SetHostSleep(t.Context(), connect.NewRequest(&pb.SetHostSleepRequest{Change: change(), Id: "attic"}))
	if err != nil {
		t.Errorf("turn the sleep off: %v", err)
	}
	c.attic.set(func() { c.attic.deaf = false }) // its clock wakes it
	c.attic.wake()
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	if output, err := line.command("node", "sleep-after", "attic", "1h").CombinedOutput(); err == nil {
		t.Errorf("the host may sleep after a failed test: %s", output)
	}
	_, err = c.deviceWith(pb.Role_ROLE_OPERATOR).nodes().TestWake(t.Context(), connect.NewRequest(&pb.TestWakeRequest{Change: change(), Id: "attic"}))
	wantCode(t, "an operator starts a test", err, connect.CodePermissionDenied)
}
