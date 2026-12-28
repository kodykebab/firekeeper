package tests

import (
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// TestHostShell runs commands in a real container that sleeps first.
func TestHostShell(t *testing.T) {
	socket := runtimeSocket(t)
	t.Parallel()
	h := newHostIn(newShellCluster(t), socket, os.Getenv("FIREKEEPER_TEST_LIBVIRT"))
	h.applyWorkloads("", shell("web", "sleep 1000", ", init: true")+"    idle: { freeze_after: 10s }\n")
	h.waitLonger("the container sleeps", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	id := h.only().GetId()
	run := func(input string, command ...string) (output, errorOutput string, exitCode int) {
		t.Helper()
		var both [2]strings.Builder
		open := h.shell(h.admin, id, false, command...)
		io.WriteString(open, input)
		open.CloseInput()
		exitCode, err := open.Output(&both[0], &both[1])
		if err != nil {
			t.Errorf("%q: %v", command, err)
		}
		return both[0].String(), both[1].String(), exitCode
	}

	start := time.Now()
	if output, errorOutput, code := run("", "sh", "-c", "echo out; echo err >&2; exit 7"); output != "out\n" || errorOutput != "err\n" || code != 7 {
		t.Errorf("output %q, errors %q, exit code %d", output, errorOutput, code)
	}
	t.Logf("a command in a sleeping container took %s", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	text := strings.Repeat("a long input. ", 100_000)
	if output, _, code := run(text, "cat"); output != text || code != 0 {
		t.Errorf("%d of %d bytes, exit code %d", len(output), len(text), code)
	}
	t.Logf("%d bytes there and back took %s", len(text), time.Since(start).Round(time.Millisecond))
	if _, _, code := run("", "absent"); code != 127 && code != 126 {
		t.Errorf("a missing program has the exit code %d", code)
	}

	// Without a command, the node starts a shell. Ctrl-P must arrive at once.
	terminal := h.shell(h.admin, id, true)
	terminal.Resize(runtime.TerminalSize{Rows: 33, Columns: 99})
	time.Sleep(time.Second)
	io.WriteString(terminal, "stty size; stty raw -echo; echo ready; head -c 1 | hexdump -C; exit 5\n")
	time.Sleep(time.Second)
	io.WriteString(terminal, "\x10")
	var screen strings.Builder
	code, err := terminal.Output(&screen, io.Discard)
	if err != nil || code != 5 || !strings.Contains(screen.String(), "33 99") || !strings.Contains(screen.String(), "00000000  10") {
		t.Errorf("exit code %d, %v, screen %q", code, err, &screen)
	}

	h.shell(h.admin, id, false, "sleep", "301").Close()
	lost := h.shell(h.admin, id, true)
	io.WriteString(lost, "sleep 302\n")
	time.Sleep(time.Second)
	lost.Close()
	stopped := h.shell(h.admin, id, true, "sleep", "303")
	time.Sleep(time.Second)
	h.process.Process.Signal(syscall.SIGTERM)
	h.process.Wait()
	stopped.Close()
	h.start()
	h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	h.waitFor("the programs of all lost shells end", func() bool {
		processes, _, _ := run("", "ps")
		return strings.Contains(processes, "sleep 1000") && !strings.Contains(processes, "sleep 30")
	})
	h.waitFor("the container sleeps again", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	// The cleanup cannot delete a frozen container.
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
}
