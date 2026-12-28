package tests

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

func runsRouter(address string) func(*agent.Options) {
	return func(options *agent.Options) { options.Router = address }
}

func routeManifest(stack, node, host string) string {
	return manifestOf(stack, node, "web:1") + "    route: { host: " + host + ", port: 8080 }\n"
}

// answerHTTP answers one request for each connection with the ID of the workload.
func answerHTTP(id string) func(net.Conn) {
	return func(connection net.Conn) {
		server := http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { io.WriteString(writer, id) })}
		listener := &oneConnection{connection: connection, closed: make(chan struct{})}
		server.ConnState = func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed || state == http.StateHijacked {
				listener.Close()
			}
		}
		server.Serve(listener)
	}
}

type oneConnection struct {
	connection net.Conn
	closed     chan struct{}
	once       sync.Once
	taken      bool
}

func (l *oneConnection) Accept() (net.Conn, error) {
	if !l.taken {
		l.taken = true
		return l.connection, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *oneConnection) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *oneConnection) Addr() net.Addr { return &net.TCPAddr{} }

// visit asks the router for a host as a browser does.
func visit(t *testing.T, router, host string) (status int, body string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+router, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Minute}
	response, err := client.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, err.Error()
	}
	return response.StatusCode, string(content)
}

func (c *cluster) waitForAnswer(router, host, want string) {
	c.Helper()
	c.waitFor(host+" answers", func() bool {
		status, body := visit(c.T, router, host)
		return status == http.StatusOK && body == want
	})
}

func TestRoutes(t *testing.T) {
	c := newCluster(t)
	address := freeAddress(t)
	arch, _ := c.addNode("arch", runsRouter(address))
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	pi, stopPi := c.addNode("pi")
	ids := map[string]string{}
	for stack, node := range map[string]string{"notes": "arch", "photos": "pi"} {
		if _, err := c.apply(c.admin, routeManifest(stack, node, stack+".local")); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
		ids[stack] = c.workload(stack).GetId()
	}
	arch.Serve(ids["notes"], answerHTTP(ids["notes"]))
	pi.Serve(ids["photos"], answerHTTP(ids["photos"]))
	c.waitForAnswer(address, "notes.local", ids["notes"])
	c.waitForAnswer(address, "photos.local", ids["photos"])
	_, port, _ := net.SplitHostPort(address)
	if url := c.workload("photos").GetUrl(); url != "http://photos.local:"+port {
		t.Errorf("the address is %q", url)
	}
	if status, _ := visit(t, address, "other.local"); status != http.StatusNotFound {
		t.Errorf("an unknown host answers %d", status)
	}
	_, err := c.apply(c.admin, routeManifest("shop", "pi", "notes.local"))
	wantCode(t, "a second workload with the host", err, connect.CodeInvalidArgument)

	// Another node must not use the way of the router.
	photos := c.workload("photos")
	ticket, err := c.admin.ticket(t.Context(), photos.GetId(), 8080)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string]identity.Key{"the admin": c.admin.key, "a stranger": newKey(t)} {
		if _, err := tunnel.OpenRoute(t.Context(), key, tunnel.Node{Key: ticket.GetAgentPublicKey(), Addresses: ticket.GetAgentAddresses()}, photos.GetId()); err == nil {
			t.Errorf("%s used the way of the router", name)
		}
	}

	target := &pb.Target{WorkloadId: photos.GetId(), ExpectedGeneration: photos.GetGeneration()}
	if _, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target}})); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("photos", pb.Summary_SUMMARY_STOPPED)
	begin := time.Now()
	if status, body := visit(t, address, "photos.local"); status != http.StatusServiceUnavailable || !strings.Contains(body, "is not ready") || time.Since(begin) > 5*time.Second {
		t.Errorf("a stopped app answers %d after %s", status, time.Since(begin))
	}
	stopPi()
	if status, body := visit(t, address, "photos.local"); status != http.StatusServiceUnavailable || !strings.Contains(body, "is not reachable") {
		t.Errorf("an app on a node that is away answers %d: %s", status, body)
	}
}

// TestRouteWithoutController checks that the router uses its saved routes after a restart.
func TestRouteWithoutController(t *testing.T) {
	c := newCluster(t)
	address := freeAddress(t)
	pi, _ := c.addNode("pi")
	c.waitForNode("pi", pb.Connectivity_CONNECTIVITY_ONLINE)
	directory := filepath.Join(t.TempDir(), "arch")
	c.enroll("arch", directory)
	stop := c.startAgent(directory, fake.New(), runsRouter(address))
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, routeManifest("photos", "pi", "photos.local")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("photos", pb.Summary_SUMMARY_RUNNING)
	id := c.workload("photos").GetId()
	pi.Serve(id, answerHTTP(id))
	c.waitForAnswer(address, "photos.local", id)
	stop()
	c.stop()
	c.startAgent(directory, fake.New(), runsRouter(address))
	c.waitForAnswer(address, "photos.local", id)
}

// TestRouteWakesWorkload covers acceptance test B09.
func TestRouteWakesWorkload(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	address := freeAddress(t)
	c.addNode("arch", runsRouter(address))
	pi, _ := c.addNode("pi")
	if _, err := c.apply(c.admin, routeManifest("notes", "pi", "notes.local")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	id := c.workload("notes").GetId()
	pi.Serve(id, answerHTTP(id))
	var requests sync.WaitGroup
	for range 50 {
		requests.Go(func() {
			if status, body := visit(t, address, "notes.local"); status != http.StatusOK || body != id {
				t.Errorf("%d %s", status, body)
			}
		})
	}
	requests.Wait()
	count := 0
	for _, call := range pi.Calls() {
		if call == "thaw" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("%d wakes in %q", count, pi.Calls())
	}
	// The connections that the router keeps must not keep the app awake.
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	if calls := pi.Calls(); !slices.Contains(calls, "freeze") {
		t.Errorf("calls %q", calls)
	}
}

// TestRouteStartsRestedWorkload checks that a long sleep stops the container and that a visit starts the same one.
func TestRouteStartsRestedWorkload(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	address := freeAddress(t)
	c.addNode("arch", runsRouter(address))
	pi, _ := c.addNode("pi")
	if _, err := c.apply(c.admin, routeManifest("notes", "pi", "notes.local")+"    idle: { freeze_after: 10s, stop_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	stopped := func() bool {
		return c.workload("notes").GetStatus().GetState() == pb.ObservedState_OBSERVED_STATE_STOPPED
	}
	c.waitLong("the container stops", stopped)
	time.Sleep(time.Second)
	workload := c.workload("notes")
	if workload.GetSummary() != pb.Summary_SUMMARY_ASLEEP || !stopped() {
		t.Errorf("a stopped idle workload: %v", workload)
	}
	id := workload.GetId()
	pi.Serve(id, answerHTTP(id))
	var requests sync.WaitGroup
	for range 10 {
		requests.Go(func() {
			if status, body := visit(t, address, "notes.local"); status != http.StatusOK || body != id {
				t.Errorf("%d %s", status, body)
			}
		})
	}
	requests.Wait()
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if calls := pi.Calls(); !slices.Equal(calls, []string{"create", "start", "freeze", "thaw", "stop", "start"}) {
		t.Errorf("calls %q", calls)
	}
	if text := c.eventText("workload.crashed"); text != "" {
		t.Errorf("the sleep looks like a crash: %s", text)
	}
}

// TestPublicRoute makes an app public and private again, also while the controller is away.
func TestPublicRoute(t *testing.T) {
	c := newCluster(t)
	home, public := freeAddress(t), freeAddress(t)
	c.addNode("arch", runsRouter(home), func(options *agent.Options) {
		options.PublicListeners = map[uint16]string{443: public}
		options.PublicAddresses = func(context.Context) ([]string, error) { return []string{"nas.example.ts.net:443"}, nil }
	})
	pi, _ := c.addNode("pi")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("pi", pb.Connectivity_CONNECTIVITY_ONLINE)
	publicManifest := func(stack string) string {
		return strings.Replace(routeManifest(stack, "pi", stack+".local"), "port: 8080 }", "port: 8080, public_port: 443 }", 1)
	}
	ids := map[string]string{}
	for stack, manifest := range map[string]string{"notes": publicManifest("notes"), "photos": routeManifest("photos", "pi", "photos.local")} {
		if _, err := c.apply(c.admin, manifest); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
		ids[stack] = c.workload(stack).GetId()
		pi.Serve(ids[stack], answerHTTP(ids[stack]))
	}
	if url := c.workload("notes").GetPublicUrl(); url != "https://nas.example.ts.net" {
		t.Errorf("the public address is %q", url)
	}
	if url := c.workload("photos").GetPublicUrl(); url != "" {
		t.Errorf("the private app has the public address %q", url)
	}
	_, err := c.apply(c.admin, publicManifest("shop"))
	wantCode(t, "a second workload with the public port", err, connect.CodeInvalidArgument)
	plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: publicManifest("notes")}))
	if err != nil || !strings.Contains(strings.Join(plan.Msg.GetStacks()[0].GetWarnings(), " "), "notes/web is public. Everybody on the internet can open it. Its address is https://nas.example.ts.net") {
		t.Errorf("the plan does not warn: %v, %v", plan, err)
	}

	c.waitForAnswer(public, "nas.example.ts.net", ids["notes"])
	c.waitForAnswer(public, "photos.local", ids["notes"]) // a stranger wrote the name of the private app
	c.waitForAnswer(home, "photos.local", ids["photos"])

	c.stop()
	c.waitForAnswer(public, "nas.example.ts.net", ids["notes"])
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)

	if _, err := c.apply(c.admin, routeManifest("notes", "pi", "notes.local")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the app is private again", func() bool {
		status, _ := visit(t, public, "nas.example.ts.net")
		return status == http.StatusNotFound
	})
}
