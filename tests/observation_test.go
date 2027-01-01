package tests

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/logind"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (d device) discovery() pbconnect.DiscoveryServiceClient {
	return pbconnect.NewDiscoveryServiceClient(d.http, remote.URL)
}

func (d device) metrics() pbconnect.MetricsServiceClient {
	return pbconnect.NewMetricsServiceClient(d.http, remote.URL)
}

var foreignID = strings.Repeat("a1", 32)

// foreignRuntime is a container runtime with one container that another tool made.
type foreignRuntime struct {
	mutex     sync.Mutex
	state     string
	runtimeID string
	requests  []string
	changed   chan struct{}
}

func (f *foreignRuntime) set(state string) {
	f.mutex.Lock()
	f.state = state
	f.mutex.Unlock()
	f.changed <- struct{}{}
}

func (f *foreignRuntime) changes() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return slices.DeleteFunc(slices.Clone(f.requests), func(request string) bool {
		return strings.HasPrefix(request, "GET ") || strings.HasPrefix(request, "HEAD ")
	})
}

func (f *foreignRuntime) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	f.mutex.Lock()
	f.requests = append(f.requests, request.Method+" "+request.URL.Path)
	state, id := f.state, f.runtimeID
	f.mutex.Unlock()
	writer.Header().Set("Api-Version", "1.44")
	switch path := request.URL.Path; {
	case strings.HasSuffix(path, "/containers/json"):
		io.WriteString(writer, `[{"Id":"`+id+`","Names":["/shop-db-1"],"Image":"postgres:17","State":"`+state+`","Labels":{"token":"hidden-label"}}]`)
	case strings.HasSuffix(path, "/json"):
		io.WriteString(writer, `{"Id":"`+id+`","Name":"/shop-db-1","State":{"Status":"`+state+`","Pid":999999,"StartedAt":"2026-01-02T03:04:05Z"},
			"Config":{"Env":["PASSWORD=hidden-value"],"Cmd":["--key=hidden-command"],"Labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"db","token":"hidden-label"}},"HostConfig":{"RestartPolicy":{"Name":"always"}}}`)
	case strings.HasSuffix(path, "/logs"):
		line := "ready\n"
		header := make([]byte, 8)
		header[0] = 1
		binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
		writer.Write(append(header, line...))
	case strings.HasSuffix(path, "/events"):
		writer.(http.Flusher).Flush()
		for {
			select {
			case <-f.changed:
				io.WriteString(writer, `{"Type":"container","Action":"die"}`+"\n")
				writer.(http.Flusher).Flush()
			case <-request.Context().Done():
				return
			}
		}
	}
}

func newForeignRuntime(t *testing.T) (*foreignRuntime, *observe.Runtime) {
	t.Helper()
	directory, err := os.MkdirTemp("", "fk") // a socket path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	listener, err := net.Listen("unix", filepath.Join(directory, "s"))
	if err != nil {
		t.Fatal(err)
	}
	foreign := &foreignRuntime{runtimeID: foreignID, state: "running", changed: make(chan struct{})}
	server := &http.Server{Handler: foreign}
	go server.Serve(listener)
	client, err := observe.NewRuntime("unix://"+listener.Addr().String(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	return foreign, client
}

func (c *cluster) discovered() *pb.Discovered {
	c.Helper()
	response, err := c.admin.discovery().List(c.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	if len(response.Msg.GetWorkloads()) == 0 {
		return nil
	}
	return response.Msg.GetWorkloads()[0]
}

// gapReasons returns the reason or "value" of each ten-second point since a time.
func (c *cluster) gapReasons(request *pb.QueryRequest) []string {
	c.Helper()
	response, err := c.admin.metrics().Query(c.Context(), connect.NewRequest(request))
	if err != nil {
		c.Fatal(err)
	}
	var reasons []string
	for _, point := range response.Msg.GetSeries()[0].GetPoints() {
		switch {
		case point.Value == nil && point.GetGapReason() == "":
			c.Error("a gap has no reason")
		case point.Value != nil:
			reasons = append(reasons, "value")
		default:
			reasons = append(reasons, point.GetGapReason())
		}
	}
	return reasons
}

func (c *cluster) eventText(kind string) string {
	c.Helper()
	response, err := c.admin.events().List(c.Context(), connect.NewRequest(&pb.EventServiceListRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	var text strings.Builder
	for _, event := range response.Msg.GetEvents() {
		if event.GetKind() == kind {
			text.WriteString(event.GetMessage() + "\n")
		}
	}
	return text.String()
}

// TestObservedContainer also searches the output for secrets.
func TestObservedContainer(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	log := c.captureLog()
	foreign, client := newForeignRuntime(t)
	broken, err := observe.NewRuntime("unix:///nonexistent/socket", false)
	if err != nil {
		t.Fatal(err)
	}
	_, stopAgent := c.addNode("arch", func(options *agent.Options) { options.Observed = []*observe.Runtime{client, broken} })
	c.waitFor("the container is found", func() bool { return c.discovered() != nil })
	found := c.discovered()
	if found.GetName() != "shop-db-1" || found.GetObserved() || !found.GetFresh() || found.GetComposeProject() != "shop" || !slices.Equal(found.GetEnvironmentNames(), []string{"PASSWORD"}) {
		t.Errorf("found %v", found)
	}
	id := found.GetId()
	_, err = c.admin.metrics().Query(t.Context(), connect.NewRequest(&pb.QueryRequest{WorkloadId: id}))
	wantCode(t, "metrics before the observation", err, connect.CodeNotFound)
	operator := c.deviceWith(pb.Role_ROLE_OPERATOR)
	_, err = operator.discovery().Observe(t.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: id}))
	wantCode(t, "observe as an operator", err, connect.CodePermissionDenied)
	if _, err := c.admin.discovery().Observe(t.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}

	resources, err := c.admin.metrics().ListResources(t.Context(), connect.NewRequest(&pb.ListResourcesRequest{}))
	if err != nil || len(resources.Msg.Nodes) != 1 || resources.Msg.Nodes[0].AvailableBytes != nil {
		t.Fatalf("reported unknown memory as available: %v %v", resources, err)
	}
	preview, err := c.plan(c.admin, anywhere("example", "64Mi", ""))
	if err != nil || !strings.Contains(strings.Join(preview.Warnings, " "), "no memory limit or recorded peak") {
		t.Fatalf("missing accounting warning: %v %v", preview, err)
	}
	c.waitFor("the logs of the container", func() bool { return c.logs(id) == "ready\n" })
	foreign.set("exited")
	c.waitFor("the event", func() bool { return strings.Contains(c.eventText("observed.changed"), "from RUNNING to ") })
	c.stop()
	c.startController()
	if saved := c.discovered(); saved.GetId() != id || !saved.GetObserved() || saved.GetFresh() {
		t.Errorf("after a restart, before the agent is back: %v", saved)
	}
	c.waitFor("a new inventory", func() bool { return c.discovered().GetFresh() })
	start := time.Now()
	c.waitLong("the reason of the missing metrics", func() bool {
		return slices.Contains(c.gapReasons(&pb.QueryRequest{WorkloadId: id, Metrics: []string{"cpu.use"}, Resolution: pb.Resolution_RESOLUTION_TEN_SECONDS, From: timestamppb.New(start.Add(-time.Minute))}), "NOT_RUNNING")
	})

	list, err := c.admin.discovery().List(t.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	events, err := c.admin.events().List(t.Context(), connect.NewRequest(&pb.EventServiceListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if failed := list.Msg.GetFailedRuntimes(); len(failed) != 1 || failed[0].GetRuntime() != "/nonexistent/socket" {
		t.Errorf("the failed runtime is hidden: %v", failed)
	}
	for _, message := range []proto.Message{list.Msg, events.Msg} {
		if content, err := protojson.Marshal(message); err != nil || strings.Contains(string(content), "hidden-") {
			t.Errorf("a reply contains a secret: %s, %v", content, err)
		}
	}
	if _, err := c.admin.discovery().Unobserve(t.Context(), connect.NewRequest(&pb.UnobserveRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}
	if c.discovered().GetObserved() {
		t.Error("the workload is still observed")
	}
	if changes := foreign.changes(); len(changes) > 0 {
		t.Errorf("the runtime got %v", changes)
	}
	stopAgent()
	c.stop()
	if strings.Contains(log.String(), "hidden-") {
		t.Error("the log contains a secret")
	}
	files, err := filepath.Glob(filepath.Join(c.configuration.Directory, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if content, err := os.ReadFile(file); err == nil && strings.Contains(string(content), "hidden-") {
			t.Errorf("%s contains a secret", file)
		}
	}
}

// foreignDomains is a libvirt with one VM of another tool.
type foreignDomains struct{}

func (foreignDomains) List(context.Context) ([]observe.Domain, error) {
	return []observe.Domain{{UUID: "4dea22b3-1d52-d8f3-2516-782e98ab3fa0", Name: "lab", State: model.ObservedRunning, RawState: "running", Description: "Source: /srv/lab/Vagrantfile"}}, nil
}

func (foreignDomains) Counters(context.Context, string) (observe.DomainCounters, error) {
	return observe.DomainCounters{MemoryBytes: 4096, CPUSeconds: -1, ReadBytes: -1, WrittenBytes: -1, ReceivedBytes: -1, TransmittedBytes: -1}, nil
}

func TestObservedVM(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch", func(options *agent.Options) { options.Domains = foreignDomains{} })
	c.waitFor("the VM is found", func() bool { return c.discovered() != nil })
	found := c.discovered()
	if found.GetKind() != pb.WorkloadKind_WORKLOAD_KIND_VM || found.GetVagrantDirectory() != "/srv/lab" {
		t.Errorf("found %v", found)
	}
	if _, err := c.admin.discovery().Observe(t.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: found.GetId()})); err != nil {
		t.Fatal(err)
	}
	c.waitLong("the memory of the VM", func() bool {
		return slices.Contains(c.gapReasons(&pb.QueryRequest{WorkloadId: found.GetId(), Metrics: []string{"memory.used"}}), "value")
	})
}

func (c *cluster) logs(id string) string {
	c.Helper()
	ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
	defer cancel()
	stream, err := c.admin.workloads().StreamLogs(ctx, connect.NewRequest(&pb.StreamLogsRequest{WorkloadId: id, Tail: 5}))
	if err != nil {
		c.Fatal(err)
	}
	defer stream.Close()
	var text strings.Builder
	for stream.Receive() {
		text.Write(stream.Msg().GetData())
	}
	return text.String()
}

// waitLong waits for something that needs more than one sample.
func (c *cluster) waitLong(what string, check func() bool) {
	c.Helper()
	for deadline := time.Now().Add(45 * time.Second); !check(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.Fatalf("timeout: %s", what)
		}
	}
}

// sleepyHost is a node whose test decides when the host sleeps.
type sleepyHost struct {
	*cluster
	containers *fake.Containers
	handler    logind.Handler
	mutex      sync.Mutex
	calls      []string // with each scan
}

func newSleepyHost(t *testing.T) *sleepyHost {
	t.Helper()
	h := &sleepyHost{cluster: newCluster(t)}
	handlers := make(chan logind.Handler, 1)
	h.containers, _ = h.addNode("arch", func(options *agent.Options) {
		options.WatchHost = func(ctx context.Context, handler logind.Handler) {
			handlers <- handler
			<-ctx.Done()
		}
		create := options.NewContainers
		options.NewContainers = func(authority string) (runtime.Containers, error) {
			containers, err := create(authority)
			containers.(*fake.Containers).Plan = func(call string) fake.Outcome {
				h.mutex.Lock()
				defer h.mutex.Unlock()
				h.calls = append(h.calls, call)
				return fake.Outcome{}
			}
			return containers, err
		}
	})
	h.handler = <-handlers
	return h
}

// takeCalls returns the calls since the last time.
func (h *sleepyHost) takeCalls() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	calls := h.calls
	h.calls = nil
	return calls
}

// TestSleep uses a fake logind.
func TestSleep(t *testing.T) {
	t.Parallel()
	h := newSleepyHost(t)
	workload := h.running("notes")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	started := time.Now()
	h.handler.Sleep(ctx)
	if ctx.Err() != nil || time.Since(started) > 500*time.Millisecond {
		t.Errorf("the agent delayed the sleep by %s", time.Since(started))
	}
	cancel()
	h.waitFor("the announcement", func() bool {
		return h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_SLEEPING).GetAnnouncedSleepAt() != nil
	})
	if h.workload("notes").GetFresh() {
		t.Error("the state of a sleeping host is fresh")
	}
	h.takeCalls()
	h.containers.Crash(workload.GetId())
	time.Sleep(time.Second)
	if calls := slices.DeleteFunc(h.takeCalls(), func(call string) bool { return call == "list" }); len(calls) > 0 {
		t.Errorf("changes during the sleep: %v", calls)
	}

	h.handler.Wake()
	h.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	calls := h.takeCalls()
	if scan, start := slices.Index(calls, "list"), slices.Index(calls, "start"); scan < 0 || start < scan {
		t.Errorf("the first change came before a scan: %v", calls)
	}
	if node := h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE); node.GetAnnouncedSleepAt() != nil {
		t.Errorf("the node still sleeps: %v", node)
	}
	if !strings.Contains(h.eventText("node.sleep"), "announced") {
		t.Error("the sleep has no event")
	}
}

func TestHostShutdown(t *testing.T) {
	t.Parallel()
	h := newSleepyHost(t)
	workload := h.running("notes")
	h.handler.Shutdown(t.Context())
	h.takeCalls()
	h.containers.Crash(workload.GetId()) // the host stops its containers
	h.waitFor("the reason", func() bool { return h.workload("notes").GetStatus().GetReason() == "HOST_STOPPING" })
	time.Sleep(time.Second)
	if calls := slices.DeleteFunc(h.takeCalls(), func(call string) bool { return call == "list" }); len(calls) > 0 {
		t.Errorf("changes during the shutdown: %v", calls)
	}
	h.handler.Wake() // somebody cancelled the shutdown
	h.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
}

// TestOfflineMinutes needs some minutes, so it only runs with FIREKEEPER_TEST_SLOW.
func TestOfflineMinutes(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_SLOW") == "" {
		t.Skip("FIREKEEPER_TEST_SLOW is not set")
	}
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	first := time.Now().Truncate(time.Minute).Add(time.Minute)
	time.Sleep(time.Until(first.Add(20 * time.Second)))
	c.stop()
	time.Sleep(time.Until(first.Add(3*time.Minute + 5*time.Second)))
	c.startController()
	request := &pb.QueryRequest{Node: "arch", Metrics: []string{"cpu.user"}, Resolution: pb.Resolution_RESOLUTION_MINUTE, From: timestamppb.New(first), To: timestamppb.New(first.Add(3 * time.Minute))}
	c.waitLong("the minutes without a controller", func() bool {
		reasons := c.gapReasons(request)
		return len(reasons) == 3 && !slices.ContainsFunc(reasons, func(reason string) bool { return reason == "OFFLINE" || reason == "NOT_RECORDED" })
	})
}
