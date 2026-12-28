package tests

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

func (d device) shellTicket(ctx context.Context, workloadID string) (*pb.CreateTicketResponse, error) {
	response, err := d.access().CreateTicket(ctx, connect.NewRequest(&pb.CreateTicketRequest{WorkloadId: workloadID, Shell: true}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (d device) openShell(ctx context.Context, ticket *pb.CreateTicketResponse, terminal bool, command ...string) (*tunnel.Shell, error) {
	return tunnel.OpenShell(ctx, d.key, tunnel.Node{Key: ticket.GetAgentPublicKey(), Addresses: ticket.GetAgentAddresses()}, identity.SignedTicket{Content: ticket.GetTicket(), Signature: ticket.GetSignature()}, terminal, command)
}

func (c *cluster) shell(from device, workloadID string, terminal bool, command ...string) *tunnel.Shell {
	c.Helper()
	ticket, err := from.shellTicket(c.Context(), workloadID)
	if err != nil {
		c.Fatal(err)
	}
	shell, err := from.openShell(c.Context(), ticket, terminal, command...)
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { shell.Close() })
	return shell
}

func newShellCluster(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t)
	c.allowShells(true)
	return c
}

func (c *cluster) allowShells(allowed bool) {
	c.Helper()
	if _, err := c.admin.access().AllowShells(c.Context(), connect.NewRequest(&pb.AllowShellsRequest{Change: change(), Allowed: allowed})); err != nil {
		c.Fatal(err)
	}
}

func (d device) access() pbconnect.AccessServiceClient {
	return pbconnect.NewAccessServiceClient(d.http, remote.URL)
}

func TestShell(t *testing.T) {
	t.Parallel()
	c := newShellCluster(t)
	arch, _ := c.addNode("arch")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	id := c.workload("notes").GetId()

	var output, errorOutput strings.Builder
	if code, err := c.shell(c.admin, id, false, "exit", "3").Output(&output, &errorOutput); code != 3 || err != nil || output.String() != "" || errorOutput.String() != "wrong" {
		t.Errorf("exit code %d, %v, output %q, errors %q", code, err, &output, &errorOutput)
	}
	sized := c.shell(c.admin, id, true, "size")
	if err := sized.Resize(runtime.TerminalSize{Rows: 33, Columns: 99}); err != nil {
		t.Fatal(err)
	}
	if code, err := sized.Output(&output, io.Discard); code != 0 || err != nil || output.String() != "33 x 99" {
		t.Errorf("exit code %d, %v, output %q", code, err, &output)
	}

	text := strings.Repeat("a long input. ", 20_000)
	copied := c.shell(c.admin, id, false, "cat")
	go func() {
		io.WriteString(copied, text)
		time.Sleep(12 * time.Second) // an open shell keeps the workload awake
		copied.CloseInput()
	}()
	output.Reset()
	if code, err := copied.Output(&output, io.Discard); code != 0 || err != nil || output.String() != text {
		t.Errorf("exit code %d, %v, %d of %d bytes", code, err, output.Len(), len(text))
	}
	if calls := arch.Calls(); strings.Join(calls, " ") != "create start freeze thaw" {
		t.Errorf("calls %q", calls)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	if events := c.eventText("workload.shell"); strings.Count(events, "a shell in the container was opened") != 3 || strings.Contains(events, "exit") {
		t.Errorf("events %q", events)
	}
}

func TestShellEndsWithItsUser(t *testing.T) {
	t.Parallel()
	c := newShellCluster(t)
	arch, stopAgent := c.addNode("arch")
	id := c.running("notes").GetId()
	hangups := func(want int) {
		t.Helper()
		c.waitFor("the end of the command", func() bool { return arch.Hangups() == want })
	}
	c.shell(c.admin, id, false, "cat").Close()
	hangups(1)

	// A device that loses its role loses its shell.
	key := newKey(t)
	deviceID, err := enroll(c, key, c.invite(pb.Role_ROLE_ADMIN, true))
	if err != nil {
		t.Fatal(err)
	}
	demoted := c.shell(c.device(key), id, false, "cat")
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: deviceID, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_OPERATOR}})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: deviceID, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN}})); err != nil {
		t.Fatal(err)
	}
	if _, err := demoted.Output(io.Discard, io.Discard); err == nil {
		t.Error("the shell of an operator stays open")
	}
	hangups(2)

	open := c.shell(c.admin, id, false, "cat")
	stopAgent()
	hangups(3)
	if _, err := open.Output(io.Discard, io.Discard); err == nil {
		t.Error("the shell outlives its agent")
	}
}

func TestShellRights(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	id := c.running("notes").GetId()
	if _, err := c.admin.shellTicket(t.Context(), id); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "fk shell-access on") {
		t.Errorf("the shell is off, but: %v", err)
	}
	if _, err := c.admin.openShell(t.Context(), must(c.admin.ticket(t.Context(), id, 80)), false, "exit", "3"); err == nil || !strings.Contains(err.Error(), "another kind") {
		t.Errorf("a ticket for a port: %v", err)
	}

	c.allowShells(true)
	key := newKey(t)
	if _, err := enroll(c, key, c.invite(pb.Role_ROLE_OPERATOR, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.device(key).shellTicket(t.Context(), id); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("an operator: %v", err)
	}
	_, err := c.device(key).access().AllowShells(t.Context(), connect.NewRequest(&pb.AllowShellsRequest{Change: change()}))
	wantCode(t, "an operator uses the switch", err, connect.CodePermissionDenied)
	ticket := must(c.admin.shellTicket(t.Context(), id))
	if _, err := c.device(key).openShell(t.Context(), ticket, false, "exit", "3"); err == nil || !strings.Contains(err.Error(), "another device") {
		t.Errorf("a stolen ticket: %v", err)
	}
	if _, err := c.admin.openShell(t.Context(), ticket, false, "exit", "3"); err != nil {
		t.Error(err)
	}
	if _, err := c.admin.openShell(t.Context(), ticket, false, "exit", "3"); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("a used ticket: %v", err)
	}
	if _, err := c.admin.open(t.Context(), must(c.admin.shellTicket(t.Context(), id))); err == nil || !strings.Contains(err.Error(), "another kind") {
		t.Errorf("a ticket for a shell in a tunnel: %v", err)
	}
}

func TestShellCommand(t *testing.T) {
	t.Parallel()
	c := newShellCluster(t)
	c.addNode("arch")
	c.running("notes")
	fk := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(input string, arguments ...string) (string, int) {
		command := fk.command(arguments...)
		command.Stdin = strings.NewReader(input)
		output, _ := command.CombinedOutput()
		return string(output), command.ProcessState.ExitCode()
	}
	if output, code := run("", "shell", "notes/web", "--", "exit", "3"); output != "wrong" || code != 3 {
		t.Errorf("%q, exit code %d", output, code)
	}
	if output, code := run("some input", "shell", "notes/web", "cat"); output != "some input" || code != 0 {
		t.Errorf("%q, exit code %d", output, code)
	}
}

func must[Value any](value Value, err error) Value {
	if err != nil {
		panic(err)
	}
	return value
}

// TestShellSwitch turns shells off while one is open, and starts with the setting of an old controller.yaml.
func TestShellSwitch(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.stop()
	c.configuration.Shell = true
	c.startController()
	arch, _ := c.addNode("arch")
	id := c.running("notes").GetId()
	fk := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(want string, arguments ...string) {
		t.Helper()
		if output, _ := fk.command(append([]string{"shell-access"}, arguments...)...).CombinedOutput(); !strings.Contains(string(output), want) {
			t.Errorf("%q: %s", arguments, output)
		}
	}
	run("Shells are on")
	run("use on or off", "yes")
	open := c.shell(c.admin, id, false, "cat")
	run("Shells are off", "off")
	if _, err := open.Output(io.Discard, io.Discard); err == nil {
		t.Error("a shell stays open after the switch is off")
	}
	c.waitFor("the end of the command", func() bool { return arch.Hangups() == 1 })

	// The old line in the file must not turn shells on again.
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	run("Shells are off")
	if _, err := c.admin.shellTicket(t.Context(), id); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a ticket while shells are off: %v", err)
	}
	run("Shells are on", "on")
	run("Shells are on", "on")
	if _, err := c.admin.shellTicket(t.Context(), id); err != nil {
		t.Error(err)
	}
	if events := c.eventText("cluster.shells"); strings.Count(events, "shells in containers") != 2 {
		t.Errorf("events %q", events)
	}
}
