package tests

import (
	"io"
	"strings"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// TestHostLinks reaches a workload of another stack by the name of a link, from an isolated and from an ordinary container.
func TestHostLinks(t *testing.T) {
	h := newHost(t)
	const wait = "trap 'exit 0' TERM; while :; do sleep 0.1; done"
	shop := h.name + "-shop"
	if _, err := h.apply(h.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: "+shop+"\nnode: arch\nworkloads:\n"+
		shell("db", "while :; do echo hello from the shop | nc -l -p 5000; done", ", init: true")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	workloads := shell("isolated", wait, ", lan: false") + shell("ordinary", wait, "")
	h.applyWorkloads("", workloads)
	h.waitLonger("both containers run", func() bool {
		list := h.stack(h.name).GetWorkloads()
		return list[0].GetSummary() == pb.Summary_SUMMARY_RUNNING && list[1].GetSummary() == pb.Summary_SUMMARY_RUNNING
	})
	h.waitForSummary(shop, pb.Summary_SUMMARY_RUNNING)
	before := h.stack(h.name).GetWorkloads()
	answer := func(workload int) string {
		var output strings.Builder
		_, err := h.runtime.Exec(t.Context(), h.stack(h.name).GetWorkloads()[workload].GetStatus().GetRuntimeId(), runtime.ExecRequest{
			Command: []string{"sh", "-c", "nc -w 5 shop-db 5000 </dev/null 2>&1"}, Input: strings.NewReader(""), Output: &output, ErrorOutput: io.Discard,
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(output.String())
	}
	reaches := func(when string) {
		t.Helper()
		for workload := range before {
			last := ""
			h.waitLonger(when+": "+before[workload].GetName()+" reaches the other stack", func() bool {
				last = answer(workload)
				return last == "hello from the shop"
			})
		}
	}

	// The containers already run when the link appears. The database sleeps, and the connection wakes it.
	h.waitLonger("the database sleeps", func() bool { return h.workload(shop).GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	h.applyWorkloads("links: { shop-db: { workload: "+shop+"/db, port: 5000 } }\n", workloads)
	reaches("a new link")
	for index, workload := range h.stack(h.name).GetWorkloads() {
		if workload.GetStatus().GetRuntimeId() != before[index].GetStatus().GetRuntimeId() {
			t.Errorf("the link replaced the container of %s", workload.GetName())
		}
	}

	// The helper outlives the agent, and the agent replaces a helper that is gone.
	h.kill()
	h.start()
	reaches("after a crash of the agent")
	if err := h.runtime.KeepLinks(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	reaches("after the loss of the helper")

	h.applyWorkloads("", workloads)
	h.waitLonger("the name is gone", func() bool { return !strings.Contains(answer(0), "hello") })
}
