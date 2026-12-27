package tests

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/libvirt"
)

// recorder passes requests to a runtime and counts them by method.
type recorder struct {
	mutex   sync.Mutex
	reads   int
	changes []string
}

// newRecorder returns the address of a socket in front of the runtime.
func newRecorder(t *testing.T, socket string) (*recorder, string) {
	t.Helper()
	r, path := &recorder{}, filepath.Join(t.TempDir(), "runtime")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "runtime"})
	proxy.FlushInterval = -1
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", strings.TrimPrefix(socket, "unix://"))
	}}
	server := &http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		r.note(request)
		proxy.ServeHTTP(writer, request)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return r, "unix://" + path
}

func (r *recorder) note(request *http.Request) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if request.Method == http.MethodGet || request.Method == http.MethodHead {
		r.reads++
	} else {
		r.changes = append(r.changes, request.Method+" "+request.URL.Path)
	}
}

// outsider changes workloads that Firekeeper does not manage.
type outsider struct {
	*host
	authority string
	image     string
	vms       *libvirt.Driver
	domain    string
}

// TestHostObservation covers acceptance test A20. FIREKEEPER_TEST_OBSERVATION is its duration, such as 30m.
func TestHostObservation(t *testing.T) {
	duration, err := time.ParseDuration(os.Getenv("FIREKEEPER_TEST_OBSERVATION"))
	if err != nil {
		t.Skip("FIREKEEPER_TEST_OBSERVATION is not a duration")
	}
	socket := runtimeSocket(t)
	t.Parallel()
	recorder, recorded := newRecorder(t, socket)
	o := &outsider{authority: "outsider-" + uuid.NewString(), domain: os.Getenv("FIREKEEPER_TEST_DOMAIN")}
	var libvirtSocket string
	calls := &libvirtRecorder{}
	if o.domain != "" {
		real := os.Getenv("FIREKEEPER_TEST_LIBVIRT")
		calls, libvirtSocket = newLibvirtRecorder(t, real)
		o.vms = libvirt.New(real)
		t.Cleanup(func() { o.vms.Kill(context.Background(), o.domain) })
	}
	o.host = newHostIn(newCluster(t), recorded, libvirtSocket)
	o.runtime = o.driver(o.authority) // the cleanup of the host then removes these containers
	if o.image, err = o.runtime.Pull(t.Context(), busybox); err != nil {
		t.Fatal(err)
	}
	names := []string{"w0", "w1", "w2", "w3"}
	for _, name := range names {
		o.create(name)
	}

	ids := map[string]string{}
	follow := func(name string) {
		wanted := o.instance(name)
		var found *pb.Discovered
		o.waitUntil(fmt.Sprintf("the controller shows %s as %s", name, wanted.State), time.Now().Add(75*time.Second), func() bool {
			found = o.find(name)
			return found.GetFresh() && (found.GetState() == pb.ObservedState_OBSERVED_STATE_RUNNING) == (wanted.State == model.ObservedRunning)
		})
		if ids[name] == "" {
			ids[name] = found.GetId()
			if _, err := o.admin.discovery().Observe(t.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: found.GetId()})); err != nil {
				t.Fatal(err)
			}
		}
	}
	if o.domain != "" {
		names = append(names, "vm")
	}
	for _, name := range names {
		follow(name)
	}
	begin, rounds := time.Now(), 0
	for end := begin.Add(duration); time.Now().Before(end); rounds++ {
		name := names[rounds%len(names)]
		before := map[string]model.Instance{}
		for _, other := range names {
			before[other] = o.instance(other)
		}
		action := o.change(name, before[name])
		follow(name)
		if name != "vm" {
			o.logs(ids[name])
		}
		time.Sleep(rand.N(10 * time.Second))
		for _, other := range names {
			if after := o.instance(other); other != name && (after.RuntimeID != before[other].RuntimeID || after.State != before[other].State || !after.StartedAt.Equal(before[other].StartedAt)) {
				t.Errorf("round %d, %s %s: %s was %+v and is %+v", rounds, action, name, other, before[other], after)
			}
		}
	}
	for name, id := range ids {
		o.waitLonger("a value of "+name, func() bool {
			reasons := o.gapReasons(&pb.QueryRequest{WorkloadId: id, Metrics: []string{"memory.used"}, From: timestamppb.New(begin)})
			return strings.Contains(strings.Join(reasons, " "), "value")
		})
	}

	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	if len(recorder.changes) > 0 || recorder.reads == 0 {
		t.Errorf("the runtime got %d reads and these changes: %v", recorder.reads, recorder.changes)
	}
	if changes := calls.changes(); len(changes) > 0 || o.domain != "" && len(calls.calls) == 0 {
		t.Errorf("libvirt got the calls %v, and these are not harmless: %v", calls.calls, changes)
	}
	t.Logf("%d changes by others. The agent sent %d reads to the runtime and the calls %v to the libvirt socket for changes", rounds, recorder.reads, calls.calls)
}

// libvirtRecorder counts the libvirt calls on the socket for changes by their procedure number.
type libvirtRecorder struct {
	mutex sync.Mutex
	calls map[uint32]int
}

// These calls open a connection and listen for events.
var harmlessCalls = map[uint32]string{1: "open", 2: "close", 66: "authentication methods", 316: "listen for events", 317: "stop listening"}

func (r *libvirtRecorder) changes() (numbers []uint32) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for number := range r.calls {
		if harmlessCalls[number] == "" {
			numbers = append(numbers, number)
		}
	}
	return numbers
}

// relay copies whole calls to libvirt. A call starts with its length, the program, the version and the procedure.
func (r *libvirtRecorder) relay(from, to net.Conn) {
	defer from.Close()
	defer to.Close()
	go func() { io.Copy(from, to); from.Close() }()
	header := make([]byte, 16)
	for {
		if _, err := io.ReadFull(from, header); err != nil {
			return
		}
		r.mutex.Lock()
		r.calls[binary.BigEndian.Uint32(header[12:])]++
		r.mutex.Unlock()
		if _, err := to.Write(header); err != nil {
			return
		}
		if _, err := io.CopyN(to, from, int64(binary.BigEndian.Uint32(header))-16); err != nil {
			return
		}
	}
}

// newLibvirtRecorder returns the path of a socket in front of libvirt. Its `-ro` neighbor is the real one.
func newLibvirtRecorder(t *testing.T, socket string) (*libvirtRecorder, string) {
	t.Helper()
	r, path := &libvirtRecorder{calls: map[uint32]int{}}, filepath.Join(t.TempDir(), "libvirt")
	if err := os.Symlink(socket+"-ro", path+"-ro"); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			from, err := listener.Accept()
			if err != nil {
				return
			}
			if to, err := net.Dial("unix", socket); err != nil {
				from.Close()
			} else {
				go r.relay(from, to)
			}
		}
	}()
	return r, path
}

func (o *outsider) create(name string) {
	o.Helper()
	id, err := o.runtime.Create(o.Context(), runtime.CreateRequest{Authority: o.authority, Image: o.image, Intent: model.Intent{
		WorkloadID: name, Stack: o.name, Name: name, Generation: 1,
		Container: &model.Container{Command: []string{"sh", "-c", "echo ready; trap 'exit 0' TERM; while :; do sleep 1; done"}, MemoryBytes: 32 << 20, CPUs: 0.5},
	}})
	if err != nil {
		o.Fatal(err)
	}
	if err := o.runtime.Start(o.Context(), id); err != nil {
		o.Fatal(err)
	}
}

func (o *outsider) instance(name string) model.Instance {
	o.Helper()
	if name == "vm" {
		return (&vmHost{o.host, o.domain, o.vms}).instance()
	}
	return o.byWorkload()[name]
}

func (o *outsider) find(name string) *pb.Discovered {
	o.Helper()
	wanted := "fk-test-obeys"
	if name != "vm" {
		wanted = runtime.ContainerName(model.Intent{Stack: o.name, Name: name, Generation: 1})
	}
	response, err := o.admin.discovery().List(o.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
	if err != nil {
		o.Fatal(err)
	}
	for _, item := range response.Msg.GetWorkloads() {
		if item.GetName() == wanted {
			return item
		}
	}
	return nil
}

// change does one thing to a workload and returns its name.
func (o *outsider) change(name string, before model.Instance) (action string) {
	o.Helper()
	ctx := o.Context()
	var err error
	switch running := before.State == model.ObservedRunning; {
	case name == "vm" && running:
		action, err = "kill", o.vms.Kill(ctx, o.domain)
	case name == "vm":
		action, err = "start", o.vms.Start(ctx, o.domain)
	case !running && rand.N(2) == 0:
		action, err = "start", o.runtime.Start(ctx, before.RuntimeID)
	case !running:
		// Compose also gives the new container the old name.
		if action, err = "replace", o.runtime.Delete(ctx, before.RuntimeID); err == nil {
			o.create(name)
		}
	case rand.N(2) == 0:
		action, err = "stop", o.runtime.Stop(ctx, before.RuntimeID)
	default:
		action, err = "kill", o.runtime.Kill(ctx, before.RuntimeID)
	}
	if err != nil {
		o.Fatal(err)
	}
	o.waitFor(action+" "+name, func() bool {
		return (o.instance(name).State == model.ObservedRunning) == (before.State != model.ObservedRunning)
	})
	return action
}
