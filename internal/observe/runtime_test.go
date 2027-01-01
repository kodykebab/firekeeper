package observe

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

const list = `[
 {"Id":"a1","Names":["/shop-db-1"],"Image":"postgres:17","State":"running","Labels":{"com.docker.compose.project":"shop","token":"label-secret"}},
 {"Id":"a2","Names":["/mine"],"Image":"x","State":"running","Labels":{"io.firekeeper.authority":"home"}},
 {"Id":"a3","Names":["/other"],"Image":"y","State":"exited","Labels":{"io.firekeeper.authority":"another"}}]`

const details = `{"Id":"a1","Name":"/shop-db-1","State":{"Status":"running","Pid":7,"StartedAt":"2026-01-02T03:04:05Z"},
 "Config":{"Image":"postgres:17","Env":["PASSWORD=env-secret","EMPTY="],"Cmd":["--key=command-secret"],"Labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"db","com.docker.compose.depends_on":"cache:service_started:true,auth:service_healthy:false","token":"label-secret"}},
 "HostConfig":{"Memory":1048576,"NetworkMode":"shop_default","RestartPolicy":{"Name":"always"}},
 "Mounts":[{"Type":"volume","Name":"shop_data","Source":"/var/lib/x","Destination":"/data","RW":true}],
 "NetworkSettings":{"Ports":{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"5432"}]},"Networks":{"shop_default":{}}}}`

// fakeRuntime answers reads and records every request.
func fakeRuntime(t *testing.T) (*Runtime, func() []string) {
	t.Helper()
	directory, err := os.MkdirTemp("", "fk") // a socket path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	path := filepath.Join(directory, "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var mutex sync.Mutex
	var requests []string
	server := &http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		requests = append(requests, request.Method+" "+request.URL.Path)
		mutex.Unlock()
		writer.Header().Set("Api-Version", "1.44")
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(request.URL.Path, "/containers/json"):
			io.WriteString(writer, list)
		case strings.HasSuffix(request.URL.Path, "/events"):
			writer.(http.Flusher).Flush()
			<-request.Context().Done()
		case strings.HasSuffix(request.URL.Path, "/containers/a1/json"):
			io.WriteString(writer, details)
		case strings.HasSuffix(request.URL.Path, "/json"):
			writer.WriteHeader(http.StatusNotFound)
			io.WriteString(writer, `{"message":"no such container"}`)
		}
	})}
	go server.Serve(listener)
	runtime, err := NewRuntime("unix://"+path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.Close(); server.Close() })
	return runtime, func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		return slices.Clone(requests)
	}
}

func TestDiscoveredContainerHasNoSecret(t *testing.T) {
	runtime, _ := fakeRuntime(t)
	workloads, err := runtime.list(t.Context(), "home", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(workloads) != 1 { // a2 is managed, and a3 is gone before the inspect
		t.Fatalf("found %+v", workloads)
	}
	got := workloads[0].Discovered
	want := model.Discovered{
		Key: model.DiscoveryKey(runtime.name, "shop-db-1"), Kind: "CONTAINER", Runtime: runtime.name, Name: "shop-db-1", State: model.ObservedRunning, RawState: "running",
		StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Image: "postgres:17", ComposeProject: "shop", ComposeService: "db", DependsOn: []string{"auth", "cache"}, Ports: []string{"127.0.0.1:5432->5432/tcp"},
		Mounts: []string{"shop_data:/data"}, Networks: []string{"shop_default"}, RestartPolicy: "always", RuntimeID: "a1", EnvironmentNames: []string{"EMPTY", "PASSWORD"}, MemoryLimitBytes: 1 << 20,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	content, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "secret") {
		t.Errorf("a secret left the agent: %s", content)
	}
}

// TestNoChangeReachesTheRuntime checks that the client for discovery refuses each change.
func TestNoChangeReachesTheRuntime(t *testing.T) {
	runtime, requests := fakeRuntime(t)
	full := runtime.client.(*client.Client)
	_, stopErr := full.ContainerStop(t.Context(), "a1", client.ContainerStopOptions{})
	_, killErr := full.ContainerKill(t.Context(), "a1", client.ContainerKillOptions{Signal: "KILL"})
	_, removeErr := full.ContainerRemove(t.Context(), "a1", client.ContainerRemoveOptions{Force: true})
	for name, err := range map[string]error{"stop": stopErr, "kill": killErr, "remove": removeErr} {
		if !errors.Is(err, errReadOnly) {
			t.Errorf("%s was not refused by the client: %v", name, err)
		}
	}

	o := New(Options{Authority: "home", Runtimes: []*Runtime{runtime}, Managed: func() []Target { return nil }, Log: slog.New(slog.DiscardHandler), Changed: func() {}})
	o.sampler.host = host{t.TempDir()}
	o.Observe([]string{model.DiscoveryKey(runtime.name, "shop-db-1")})
	o.discoverOnce(t)
	if frame := o.sampler.sample(t.Context(), o.targets()); len(frame) != 2 {
		t.Errorf("the observed container has no metrics: %v", frame)
	}
	for _, request := range requests() {
		if !strings.HasPrefix(request, "GET ") && !strings.HasPrefix(request, "HEAD ") {
			t.Errorf("the runtime got %s", request)
		}
	}
}

func (o *Observer) discoverOnce(t *testing.T) {
	t.Helper()
	inventory := o.scan(t.Context())
	if len(inventory.Workloads) != 1 || len(inventory.Failed) != 0 {
		t.Fatalf("inventory: %+v", inventory)
	}
	o.inventory = inventory
}

func TestFailedRuntimeIsNamed(t *testing.T) {
	working, _ := fakeRuntime(t)
	broken, err := NewRuntime("unix:///nonexistent/socket", false)
	if err != nil {
		t.Fatal(err)
	}
	o := New(Options{Authority: "home", Runtimes: []*Runtime{broken, working}, Managed: func() []Target { return nil }, Log: slog.New(slog.DiscardHandler)})
	inventory := o.scan(t.Context())
	if len(inventory.Workloads) != 1 || !slices.Equal(inventory.Failed, []string{"/nonexistent/socket"}) {
		t.Errorf("inventory: %+v", inventory)
	}
}

// TestRealRuntime reads the runtime in FIREKEEPER_TEST_RUNTIME and samples what runs there.
func TestRealRuntime(t *testing.T) {
	socket := os.Getenv("FIREKEEPER_TEST_RUNTIME")
	if socket == "" {
		t.Skip("FIREKEEPER_TEST_RUNTIME is not set")
	}
	runtime, err := NewRuntime(socket, true)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	o := New(Options{Authority: "test", Runtimes: []*Runtime{runtime}, Managed: func() []Target { return nil }, Log: slog.Default()})
	o.inventory = o.scan(t.Context())
	if len(o.inventory.Failed) > 0 || len(o.inventory.Workloads) == 0 {
		t.Fatalf("%d workloads, failed %v", len(o.inventory.Workloads), o.inventory.Failed)
	}
	var keys []string
	for _, workload := range o.inventory.Workloads {
		keys = append(keys, workload.Key)
	}
	o.Observe(keys)
	o.sampler.sample(t.Context(), o.targets())
	time.Sleep(3 * time.Second)
	frame := o.sampler.sample(t.Context(), o.targets())
	content, err := frame.Encode()
	if err != nil {
		t.Fatal(err)
	}
	gaps := map[metrics.Gap][]string{}
	running := 0
	for _, target := range o.targets() {
		if target.Running {
			running++
		}
		for name, reading := range frame[target.ID] {
			if target.Running && reading.Gap != metrics.GapNone && !slices.Contains(gaps[reading.Gap], name) {
				gaps[reading.Gap] = append(gaps[reading.Gap], name)
			}
		}
	}
	t.Logf("%d workloads, %d running, a frame has %d bytes, gaps of running workloads: %v", len(keys), running, len(content), gaps)
}
