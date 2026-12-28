package tests

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// TestHostIsolation covers acceptance test B12. FIREKEEPER_TEST_PEER is the TCP address of another machine in a
// private network, which each container on this host can reach.
func TestHostIsolation(t *testing.T) {
	h := newHost(t)
	peer := os.Getenv("FIREKEEPER_TEST_PEER")
	if peer == "" {
		t.Fatal("FIREKEEPER_TEST_PEER is not set")
	}
	address, err := transport.LANAddress()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	self := listener.Addr().String()

	const serve = "while :; do echo hello | nc -l -p 5000; done"
	route := "    health: { tcp: 5000, interval: 1s }\n    route: { host: " + h.name + ".local, port: 5000 }\n"
	other := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "-other\nnode: arch\nworkloads:\n" +
		shell("web", serve, ", init: true") + "    route: { host: " + h.name + "-other.local, port: 5000 }\n"
	if _, err := h.apply(h.admin, other); err != nil {
		t.Fatal(err)
	}
	// The database sleeps when the app joins the stack. The first connection wakes it.
	database := shell("db", serve, ", init: true") + "    idle: { freeze_after: 10s }\n"
	h.applyWorkloads("", database)
	h.waitLonger("the database sleeps", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	h.applyWorkloads("", database+shell("web", serve, ", init: true")+route+"    depends_on: { db: started }\n")
	h.waitForSummary(h.name+"-other", pb.Summary_SUMMARY_RUNNING)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	h.waitFor("the health check reaches the isolated container", func() bool {
		return h.stack(h.name).GetWorkloads()[1].GetStatus().GetHealth() == pb.Health_HEALTH_HEALTHY
	})

	command := func(stack string, workload int, script string) (string, bool) {
		t.Helper()
		var output strings.Builder
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		code, err := h.runtime.Exec(ctx, h.stack(stack).GetWorkloads()[workload].GetStatus().GetRuntimeId(),
			runtime.ExecRequest{Command: []string{"sh", "-c", script}, Input: strings.NewReader(""), Output: &output, ErrorOutput: io.Discard})
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(output.String()), code == 0
	}
	check := func(what string, workload int, target string, want bool) {
		t.Helper()
		host, port, _ := net.SplitHostPort(target)
		if _, reached := command(h.name, workload, "nc -w 3 -z "+host+" "+port); reached != want {
			t.Errorf("%s: reached %s is %t, want %t", what, target, reached, want)
		}
	}
	const db, web = 0, 1
	otherAddress, _ := command(h.name+"-other", 0, "hostname -i | cut -d' ' -f1")
	if _, err := netip.ParseAddr(otherAddress); err != nil {
		t.Fatal(err)
	}
	gateway, _ := command(h.name, web, "ip route | awk '/^default/ { print $3 }'")
	isolated := func(when string) {
		t.Helper()
		check(when+": another machine", web, peer, false)
		check(when+": this host", web, self, false)
		check(when+": this host through the gateway", web, strings.Replace(self, address, gateway, 1), false)
		check(when+": another stack", web, otherAddress+":5000", false)
		check(when+": the internet", web, "1.1.1.1:443", true)
		check(when+": the internet by name", web, "example.com:443", true)
		check(when+": its own stack", web, "db:5000", true)
	}
	isolated("first start")
	check("a container without a route: another machine", db, peer, true)
	check("a container without a route: this host", db, self, true)
	check("a container without a route: the isolated one", db, "web:5000", true)

	before := h.stack(h.name).GetWorkloads()[web].GetStatus()
	if err := h.runtime.Kill(t.Context(), before.GetRuntimeId()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the same container runs again", func() bool {
		now := h.stack(h.name).GetWorkloads()[web]
		return now.GetSummary() == pb.Summary_SUMMARY_RUNNING && now.GetStatus().GetStartedAt().AsTime().After(before.GetStartedAt().AsTime())
	})
	if now := h.stack(h.name).GetWorkloads()[web].GetStatus(); now.GetRuntimeId() != before.GetRuntimeId() {
		t.Error("the container was replaced")
	}
	isolated("second start")

	h.applyWorkloads("", database+shell("web", serve, ", init: true, lan: true")+route+"    depends_on: { db: started }\n")
	h.waitFor("the version with LAN access runs alone", func() bool {
		workload := h.stack(h.name).GetWorkloads()[web]
		return workload.GetSummary() == pb.Summary_SUMMARY_RUNNING && workload.GetStatus().GetObservedGeneration() == 2 && len(h.instances()) == 3
	})
	check("with lan: another machine", web, peer, true)
	check("with lan: this host", web, self, true)
}
