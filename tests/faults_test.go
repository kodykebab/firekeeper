package tests

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// faultyNetwork is the only way from the agent to the controller.
type faultyNetwork struct {
	listener net.Listener
	target   string

	mutex       sync.Mutex
	open        chan struct{} // closed while bytes pass
	refuses     bool
	delay       time.Duration
	connections map[net.Conn]bool
}

func newFaultyNetwork(t *testing.T, target string) *faultyNetwork {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &faultyNetwork{listener: listener, target: target, open: make(chan struct{}), connections: map[net.Conn]bool{}}
	close(n.open)
	go n.accept()
	t.Cleanup(func() { listener.Close(); n.heal(); n.cut() })
	return n
}

func (n *faultyNetwork) accept() {
	for {
		from, err := n.listener.Accept()
		if err != nil {
			return
		}
		to, err := net.Dial("tcp", n.target)
		n.mutex.Lock()
		if err != nil || n.refuses {
			from.Close()
			if err == nil {
				to.Close()
			}
		} else {
			n.connections[from], n.connections[to] = true, true
			go n.copy(from, to)
			go n.copy(to, from)
		}
		n.mutex.Unlock()
	}
}

func (n *faultyNetwork) copy(from, to net.Conn) {
	buffer := make([]byte, 64<<10)
	for {
		count, err := from.Read(buffer)
		n.pass() // a lost network also hides the end of a connection
		if err == nil {
			_, err = to.Write(buffer[:count])
		}
		if err != nil {
			from.Close()
			to.Close()
			n.mutex.Lock()
			delete(n.connections, from)
			n.mutex.Unlock()
			return
		}
	}
}

func (n *faultyNetwork) pass() {
	n.mutex.Lock()
	open, delay := n.open, n.delay
	n.mutex.Unlock()
	<-open
	time.Sleep(delay)
}

// hold keeps all bytes back, as a lost network does.
func (n *faultyNetwork) hold() {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	n.open = make(chan struct{})
}

// cut closes all connections and refuses new ones.
func (n *faultyNetwork) cut() {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	n.refuses = true
	for connection := range n.connections {
		connection.Close()
	}
}

func (n *faultyNetwork) slow() {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	n.delay = 2 * time.Second
}

func (n *faultyNetwork) heal() {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	n.refuses, n.delay = false, 0
	select {
	case <-n.open:
	default:
		close(n.open)
	}
}

// TestHostFaults covers acceptance test A24. FIREKEEPER_TEST_FAULTS is its duration, such as 1h.
func TestHostFaults(t *testing.T) {
	duration, err := time.ParseDuration(os.Getenv("FIREKEEPER_TEST_FAULTS"))
	if err != nil {
		t.Skip("FIREKEEPER_TEST_FAULTS is not a duration")
	}
	socket := runtimeSocket(t)
	t.Parallel()
	c := newCluster(t)
	network := newFaultyNetwork(t, c.configuration.Listen[0])
	c.configuration.Addresses = []string{network.listener.Addr().String()}
	apart := c.runApart()
	h := newHostIn(c, socket, "")
	const count = 6
	var workloads strings.Builder
	for number := range count {
		workloads.WriteString(shell(fmt.Sprint("w", number), "trap 'exit 0' TERM; while :; do sleep 1; done", ""))
	}
	h.applyWorkloads("", workloads.String())
	h.waitUntil("all workloads run", time.Now().Add(2*time.Minute), func() bool { return h.settled(count) })

	faults := []struct {
		name   string
		inject func()
	}{{"hold", network.hold}, {"cut", network.cut}, {"slow", network.slow}}
	lengths := []time.Duration{3 * time.Second, 10 * time.Second, 20 * time.Second, 35 * time.Second, 70 * time.Second}
	var ofAgent, ofController []usage
	end := time.Now().Add(duration)
	for round := 0; time.Now().Before(end); round++ {
		next := time.Now().Add(time.Minute)
		fault, length := faults[round%len(faults)], lengths[round%len(lengths)]
		before := h.byWorkload()
		restarted := h.stack(h.name).GetWorkloads()[round%count]
		fault.inject()
		if _, err := h.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(restarted)}})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(length)
		if length > time.Minute && fault.name != "slow" {
			h.wantUnreachable()
		}
		network.heal()
		healed := time.Now()
		h.waitUntil("the cluster is settled after "+fault.name, healed.Add(90*time.Second), func() bool { return h.settled(count) })
		recovery := time.Since(healed)
		for id, instance := range h.byWorkload() {
			if same := instance.RuntimeID == before[id].RuntimeID && instance.StartedAt.Equal(before[id].StartedAt); same == (id == restarted.GetId()) {
				t.Errorf("round %d, %s for %s: workload %s was %+v and is %+v", round, fault.name, length, id, before[id], instance)
			}
		}
		ofAgent = append(ofAgent, h.usage(h.process.Process.Pid, h.directory))
		ofController = append(ofController, h.usage(apart.process.Process.Pid, h.configuration.Directory))
		fmt.Printf("round %d %s %s: settled after %s, agent %v, controller %v\n", round, fault.name, length, recovery.Round(100*time.Millisecond), ofAgent[round], ofController[round])
		time.Sleep(time.Until(next))
	}
	h.wantStable("agent", ofAgent, 60)
	h.wantStable("controller", ofController, 128)
}

// settled reports whether every workload runs its newest generation in one container.
func (h *host) settled(count int) bool {
	workloads := h.stack(h.name).GetWorkloads()
	for _, workload := range workloads {
		if workload.GetSummary() != pb.Summary_SUMMARY_RUNNING || workload.GetStatus().GetObservedGeneration() != workload.GetGeneration() {
			return false
		}
	}
	return len(workloads) == count && len(h.instances()) == count
}

func (h *host) byWorkload() map[string]model.Instance {
	h.Helper()
	found := map[string]model.Instance{}
	for _, instance := range h.instances() {
		found[instance.WorkloadID] = instance
	}
	return found
}

func (h *host) wantUnreachable() {
	h.Helper()
	response, err := h.admin.nodes().List(h.Context(), connect.NewRequest(&pb.NodeServiceListRequest{}))
	if err != nil {
		h.Fatal(err)
	}
	if connectivity := response.Msg.GetNodes()[0].GetConnectivity(); connectivity != pb.Connectivity_CONNECTIVITY_UNREACHABLE {
		h.Errorf("the lost node is %s", connectivity)
	}
	if running := h.running(); running > 0 {
		h.Errorf("%d workloads of a lost node are shown as running", running)
	}
}

// usage is what a process holds.
type usage struct{ memoryMiB, files, diskMiB float64 }

func (u usage) String() string {
	return fmt.Sprintf("%.1f MiB %.0f files %.1f MiB disk", u.memoryMiB, u.files, u.diskMiB)
}

func (h *host) usage(processID int, directory string) usage {
	h.Helper()
	process := fmt.Sprintf("/proc/%d", processID)
	memory, err := os.ReadFile(process + "/statm")
	if err != nil {
		h.Fatal(err)
	}
	pages, err := strconv.Atoi(strings.Fields(string(memory))[1])
	if err != nil {
		h.Fatal(err)
	}
	files, err := os.ReadDir(process + "/fd")
	if err != nil {
		h.Fatal(err)
	}
	var disk int64
	filepath.WalkDir(directory, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil {
			if information, err := entry.Info(); err == nil {
				disk += information.Size()
			}
		}
		return nil // a file can disappear during the walk
	})
	return usage{float64(pages*os.Getpagesize()) / (1 << 20), float64(len(files)), float64(disk) / (1 << 20)}
}

// wantStable compares the last third of the rounds with the rounds after the warm-up.
func (h *host) wantStable(name string, samples []usage, memoryTargetMiB float64) {
	h.Helper()
	count := len(samples)
	early, late := samples[count/6:count/2+1], samples[count-count/3-1:]
	for _, check := range []struct {
		what         string
		value        func(usage) float64
		growth, most float64
	}{
		{"MiB of memory", func(u usage) float64 { return u.memoryMiB }, 10, memoryTargetMiB},
		{"open files", func(u usage) float64 { return u.files }, 3, 100},
		{"MiB on disk", func(u usage) float64 { return u.diskMiB }, 20, 200},
	} {
		from, to := median(early, check.value), median(late, check.value)
		h.Logf("%s: %.1f, then %.1f %s", name, from, to, check.what)
		if to-from > check.growth || to > check.most {
			h.Errorf("the %s went from %.1f to %.1f %s", name, from, to, check.what)
		}
	}
}

func median(samples []usage, value func(usage) float64) float64 {
	var values []float64
	for _, sample := range samples {
		values = append(values, value(sample))
	}
	slices.Sort(values)
	return values[len(values)/2]
}
