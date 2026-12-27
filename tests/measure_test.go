package tests

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostTargets measures the targets of section 18 with 20 containers. The controller runs in
// the test process, so its memory is measured on an installed host instead.
func TestHostTargets(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_TARGETS") == "" {
		t.Skip("FIREKEEPER_TEST_TARGETS is not set")
	}
	h := newHost(t)
	var workloads strings.Builder
	for number := range 20 {
		workloads.WriteString(shell(fmt.Sprintf("w%02d", number), "trap 'exit 0' TERM; while :; do sleep 1; done", ""))
	}
	h.applyWorkloads("", workloads.String())
	h.waitUntil("20 workloads run", time.Now().Add(2*time.Minute), func() bool { return h.running() == 20 })

	var accepted, saved, seen []time.Duration
	for round := range 40 {
		workload := h.stack(h.name).GetWorkloads()[round%20]
		start := time.Now()
		if _, err := h.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(workload)}})); err != nil {
			t.Fatal(err)
		}
		accepted = append(accepted, time.Since(start))
		start = time.Now()
		h.waitFor("the agent saved the change", func() bool {
			return h.stack(h.name).GetWorkloads()[round%20].GetStatus().GetAcceptedGeneration() > workload.GetGeneration()
		})
		saved = append(saved, time.Since(start))
	}
	h.waitUntil("all workloads run again", time.Now().Add(2*time.Minute), func() bool { return h.running() == 20 })
	for _, instance := range h.instances()[:10] {
		start := time.Now()
		if err := h.runtime.Kill(t.Context(), instance.RuntimeID); err != nil {
			t.Fatal(err)
		}
		h.waitFor("the controller shows the exit", func() bool {
			for _, workload := range h.stack(h.name).GetWorkloads() {
				if workload.GetId() == instance.WorkloadID {
					status := workload.GetStatus()
					return status.GetState() != pb.ObservedState_OBSERVED_STATE_RUNNING || !status.GetStartedAt().AsTime().Equal(instance.StartedAt)
				}
			}
			return false
		})
		seen = append(seen, time.Since(start))
	}
	time.Sleep(time.Minute) // the memory settles
	memory := h.memory()
	h.kill()
	start := time.Now()
	h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_STALE)
	h.waitUntil("the node is unreachable", start.Add(2*time.Minute), func() bool {
		response, err := h.admin.nodes().List(t.Context(), connect.NewRequest(&pb.NodeServiceListRequest{}))
		return err == nil && response.Msg.GetNodes()[0].GetConnectivity() == pb.Connectivity_CONNECTIVITY_UNREACHABLE
	})
	lost := time.Since(start)
	h.start()

	t.Logf("accept a change, p95: %v", h.within(accepted, 500*time.Millisecond))
	t.Logf("commit to agent save, p95: %v", h.within(saved, time.Second))
	t.Logf("runtime change to the API, p95: %v", h.within(seen, 2*time.Second))
	t.Logf("detection of a lost node: %v", h.within([]time.Duration{lost}, 65*time.Second))
	t.Logf("agent memory with 20 workloads: %s", memory)
}

func (h *host) running() (count int) {
	for _, workload := range h.stack(h.name).GetWorkloads() {
		if workload.GetSummary() == pb.Summary_SUMMARY_RUNNING {
			count++
		}
	}
	return count
}

// within returns the 95th percentile and compares it with the target.
func (h *host) within(samples []time.Duration, target time.Duration) time.Duration {
	h.Helper()
	slices.Sort(samples)
	result := samples[(len(samples)*95+99)/100-1]
	if result >= target {
		h.Errorf("%v is above the target of %v", result, target)
	}
	return result.Round(time.Millisecond)
}

// memory returns the resident memory of the agent now and at its highest.
func (h *host) memory() string {
	h.Helper()
	content, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", h.process.Process.Pid))
	if err != nil {
		h.Fatal(err)
	}
	var found []string
	for line := range strings.Lines(string(content)) {
		if strings.HasPrefix(line, "VmRSS") || strings.HasPrefix(line, "VmHWM") {
			found = append(found, strings.Join(strings.Fields(line), " "))
		}
	}
	return strings.Join(found, ", ")
}
