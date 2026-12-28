package tests

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/dns/dnsmessage"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// lookUp asks the local network for a name with multicast DNS, as a simple client does.
func lookUp(t *testing.T, address, name string) netip.Addr {
	t.Helper()
	socket, err := net.ListenPacket("udp4", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	question := dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	query, err := (&dnsmessage.Message{Header: dnsmessage.Header{ID: 1}, Questions: []dnsmessage.Question{question}}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := socket.WriteTo(query, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}); err != nil {
			t.Fatal(err)
		}
		socket.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		buffer := make([]byte, 1500)
		size, _, err := socket.ReadFrom(buffer)
		if err != nil {
			continue
		}
		var answer dnsmessage.Message
		if err := answer.Unpack(buffer[:size]); err != nil || len(answer.Answers) != 1 {
			t.Fatalf("%v, %v", answer, err)
		}
		return netip.AddrFrom4(answer.Answers[0].Body.(*dnsmessage.AResource).A)
	}
	t.Errorf("nobody answers for %s", name)
	return netip.Addr{}
}

// TestHostRoute covers acceptance test B09 on a real runtime, and a switch while requests arrive.
func TestHostRoute(t *testing.T) {
	h := newHost(t)
	address, err := transport.LANAddress()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	router := listener.Addr().String()
	listener.Close()
	h.kill()
	configuration, err := os.OpenFile(h.directory+".yaml", os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(configuration, "router: %s\n", router)
	configuration.Close()
	h.start()

	_, port, _ := net.SplitHostPort(router)
	host := "fk-test-" + port + ".local" // the tests of three runtimes share one network
	workload := func(text string) string {
		return shell("web", "mkdir /www; echo "+text+" > /www/index.html; httpd -p 80 -h /www; sleep 1000", ", init: true") +
			"    health: { http: { port: 80, path: / }, interval: 1s }\n    route: { host: " + host + ", port: 80 }\n    idle: { freeze_after: 10s }\n"
	}
	h.applyWorkloads("", workload("one"))
	h.waitLonger("the container sleeps", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	if found := lookUp(t, address, host); found.String() != address {
		t.Errorf("%s has the address %s, want %s", host, found, address)
	}
	before := h.instances()[0]
	begin := time.Now()
	var first atomic.Int64
	var requests sync.WaitGroup
	for range 50 {
		requests.Go(func() {
			if status, body := visit(t, router, host); status != http.StatusOK || body != "one\n" {
				t.Errorf("%d %s", status, body)
			}
			first.CompareAndSwap(0, int64(time.Since(begin)))
		})
	}
	requests.Wait()
	t.Logf("a sleeping app gave its first answer after %s, and 50 answers after %s",
		time.Duration(first.Load()).Round(time.Millisecond), time.Since(begin).Round(time.Millisecond))
	if after := h.instances()[0]; after.ProcessID != before.ProcessID {
		t.Error("the container was replaced")
	}
	h.waitFor("the container sleeps again", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	if idle := h.idle(h.admin)[0]; idle.GetWakes() != 1 {
		t.Errorf("50 visitors made %d wakes", idle.GetWakes())
	} else {
		t.Logf("the wake took %s", idle.GetWakeP50().AsDuration())
	}

	h.applyWorkloads("", workload("two"))
	client := http.Client{Timeout: 40 * time.Second}
	count, newest := 0, ""
	for deadline := time.Now().Add(30 * time.Second); newest != "two\n" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+router, nil)
		request.Host = host
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if count++; err != nil || response.StatusCode != http.StatusOK || !strings.Contains("one\ntwo\n", string(body)) {
			t.Errorf("request %d: %d %s, %v", count, response.StatusCode, body, err)
		}
		newest = string(body)
	}
	if t.Logf("%d requests during the switch", count); newest != "two\n" {
		t.Error("the new version never answered")
	}
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
	begin = time.Now()
	if status, _ := visit(t, router, host); status != http.StatusServiceUnavailable || time.Since(begin) > 5*time.Second {
		t.Errorf("a stopped app answers %d after %s", status, time.Since(begin))
	}
}
