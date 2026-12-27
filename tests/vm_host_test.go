package tests

import (
	"context"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/libvirt"
)

// vmHost is a host with a disposable domain that is shut off at the start of the test.
type vmHost struct {
	*host
	domain string
	driver *libvirt.Driver
}

func newVMHost(t *testing.T, variable string) *vmHost {
	t.Helper()
	socket, domain := os.Getenv("FIREKEEPER_TEST_LIBVIRT"), os.Getenv(variable)
	if socket == "" || domain == "" {
		t.Skipf("FIREKEEPER_TEST_LIBVIRT or %s is not set", variable)
	}
	h := &vmHost{newHost(t), domain, libvirt.New(socket)}
	if state := h.instance().State; state != model.ObservedStopped {
		t.Fatalf("the test domain is %s", state)
	}
	t.Cleanup(func() {
		h.kill()
		h.driver.Kill(context.Background(), domain)
	})
	return h
}

func (h *vmHost) instance() model.Instance {
	h.Helper()
	instances, err := h.driver.List(h.Context(), []string{h.domain})
	if err != nil || len(instances) != 1 {
		h.Fatalf("%+v, %v", instances, err)
	}
	return instances[0]
}

func (h *vmHost) bind(more string) {
	h.Helper()
	h.applyWorkloads("", "  devbox:\n    vm: { domain: "+h.domain+" }\n    ssh: { user: root }\n"+more)
}

func (h *vmHost) waitForGeneration(generation uint64) {
	h.Helper()
	h.waitFor("the new generation runs", func() bool {
		return h.only().GetSummary() == pb.Summary_SUMMARY_RUNNING && h.only().GetStatus().GetObservedGeneration() == generation
	})
}

// connects reports whether the port answers through a tunnel with this text.
func (h *vmHost) connects(port uint32, request, answer string) bool {
	h.Helper()
	ticket, err := h.admin.ticket(h.Context(), h.only().GetId(), port)
	if err != nil {
		return false
	}
	connection, err := h.admin.open(h.Context(), ticket)
	if err != nil {
		return false
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(connection, request)
	content := make([]byte, len(answer))
	_, err = io.ReadFull(connection, content)
	return err == nil && string(content) == answer
}

// TestHostVM covers acceptance tests A05 and A23 and the way through a tunnel with a real domain.
// It restarts the libvirt daemon of the test host.
func TestHostVM(t *testing.T) {
	h := newVMHost(t, "FIREKEEPER_TEST_DOMAIN")
	h.bind("    health: { tcp: 8080 }\n")
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	h.waitFor("the web server of the VM", func() bool { return h.connects(8080, "GET / HTTP/1.0\r\n\r\n", "HTTP/1.") })
	h.waitFor("the SSH server of the VM", func() bool { return h.connects(22, "", "SSH-2.0-") })
	h.waitFor("the VM is healthy", func() bool { return h.only().GetStatus().GetHealth() == pb.Health_HEALTH_HEALTHY })
	if memory := h.only().GetStatus().GetMemoryBytes(); memory != 96<<20 {
		t.Errorf("the memory is %d", memory)
	}

	before := h.instance()
	command(t, "systemctl", "restart", "libvirtd")
	h.waitFor("libvirt is back", func() bool { return h.connects(8080, "GET / HTTP/1.0\r\n\r\n", "HTTP/1.") })
	if after := h.instance(); !after.StartedAt.Equal(before.StartedAt) {
		t.Errorf("the domain started again: %s, %s", before.StartedAt, after.StartedAt)
	}

	for generation := uint64(2); generation <= 6; generation++ {
		if _, err := h.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(rand.N(3 * time.Second))
		h.kill()
		h.start()
		h.waitForGeneration(generation)
		h.waitFor("the web server of the VM", func() bool { return h.connects(8080, "GET / HTTP/1.0\r\n\r\n", "HTTP/1.") })
	}
	// The second restart meets a guest that still starts and loses the first request.
	for generation := uint64(7); generation <= 8; generation++ {
		if _, err := h.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
			t.Fatal(err)
		}
		h.waitForGeneration(generation)
	}
	if blocked := h.eventText("job.blocked"); blocked != "" {
		t.Errorf("a restart was blocked: %s", blocked)
	}
	started := h.instance().StartedAt
	time.Sleep(3 * time.Second)
	if after := h.instance(); after.State != model.ObservedRunning || !after.StartedAt.Equal(started) {
		t.Errorf("the domain changed after the last restart: %+v", after)
	}

	stack := h.stack(h.name)
	if _, err := h.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: h.name, Revision: stack.GetRevision()})); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the stack is gone", func() bool {
		_, err := h.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: h.name}))
		return connect.CodeOf(err) == connect.CodeNotFound
	})
	if after := h.instance(); after.State != model.ObservedRunning || !after.StartedAt.Equal(started) {
		t.Errorf("the removal changed the domain: %+v", after)
	}
	h.observe()
}

// observe finds the domain that nobody manages now and reads its metrics.
func (h *vmHost) observe() {
	h.Helper()
	var found *pb.Discovered
	h.waitUntil("the domain is found", time.Now().Add(time.Minute), func() bool {
		response, err := h.admin.discovery().List(h.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
		if err != nil {
			h.Fatal(err)
		}
		for _, item := range response.Msg.GetWorkloads() {
			if item.GetKind() == pb.WorkloadKind_WORKLOAD_KIND_VM && strings.HasSuffix(item.GetName(), "obeys") {
				found = item
			}
		}
		return found != nil
	})
	if found.GetState() != pb.ObservedState_OBSERVED_STATE_RUNNING || found.GetMemoryLimitBytes() != 96<<20 {
		h.Errorf("found %v", found)
	}
	start := time.Now()
	if _, err := h.admin.discovery().Observe(h.Context(), connect.NewRequest(&pb.ObserveRequest{Change: change(), Id: found.GetId()})); err != nil {
		h.Fatal(err)
	}
	for _, metric := range []string{"cpu.use", "memory.used", "network.receive"} {
		h.waitLonger("a value of "+metric, func() bool {
			return slices.Contains(h.gapReasons(&pb.QueryRequest{WorkloadId: found.GetId(), Metrics: []string{metric}, Resolution: pb.Resolution_RESOLUTION_TEN_SECONDS, From: timestamppb.New(start.Add(-10 * time.Second))}), "value")
		})
	}
}

// TestHostVMStopTimeout covers acceptance test A10 with a real domain that ignores the request.
func TestHostVMStopTimeout(t *testing.T) {
	h := newVMHost(t, "FIREKEEPER_TEST_STUBBORN_DOMAIN")
	h.bind("    stop_timeout: 3s\n")
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	time.Sleep(5 * time.Second) // the guest starts
	before := h.instance()
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_BLOCKED)
	if reason := h.only().GetStatus().GetReason(); reason != "STOP_TIMEOUT" {
		t.Errorf("reason %s", reason)
	}
	time.Sleep(12 * time.Second)
	if after := h.instance(); after.State != model.ObservedRunning || !after.StartedAt.Equal(before.StartedAt) {
		t.Fatalf("the domain changed: %+v", after)
	}
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}, Force: true})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
}
