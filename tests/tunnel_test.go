package tests

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

func (d device) ticket(ctx context.Context, workloadID string, port uint32) (*pb.CreateTicketResponse, error) {
	response, err := pbconnect.NewAccessServiceClient(d.http, remote.URL).CreateTicket(ctx, connect.NewRequest(&pb.CreateTicketRequest{WorkloadId: workloadID, Port: port}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (d device) open(ctx context.Context, ticket *pb.CreateTicketResponse) (net.Conn, error) {
	return tunnel.Open(ctx, d.key, tunnel.Node{Key: ticket.GetAgentPublicKey(), Addresses: ticket.GetAgentAddresses()}, identity.SignedTicket{Content: ticket.GetTicket(), Signature: ticket.GetSignature()})
}

func (c *cluster) openTunnel(from device, workloadID string) net.Conn {
	c.Helper()
	ticket, err := from.ticket(c.Context(), workloadID, 8080)
	if err != nil {
		c.Fatal(err)
	}
	connection, err := from.open(c.Context(), ticket)
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { connection.Close() })
	return connection
}

// echo checks that the tunnel reaches the workload with this ID.
func (c *cluster) echo(connection net.Conn, workloadID string) {
	c.Helper()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintln(connection, "hello")
	if answer, err := bufio.NewReader(connection).ReadString('\n'); err != nil || answer != workloadID+" hello\n" {
		c.Errorf("%q, %v", answer, err)
	}
}

// runStack applies a stack, waits for it and lets its workload answer each line with its own ID.
func (c *cluster) runStack(stack, node string, serve func(id string, service func(net.Conn))) string {
	c.Helper()
	if _, err := c.apply(c.admin, manifestOf(stack, node, "web:1")); err != nil {
		c.Fatal(err)
	}
	c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
	id := c.workload(stack).GetId()
	serve(id, answerWith(id))
	return id
}

func answerWith(id string) func(net.Conn) {
	return func(connection net.Conn) {
		defer connection.Close()
		for lines := bufio.NewScanner(connection); lines.Scan(); {
			fmt.Fprintf(connection, "%s %s\n", id, lines.Text())
		}
	}
}

func TestTickets(t *testing.T) {
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	pi, _ := c.addNode("pi")
	notes, photos := c.runStack("notes", "arch", arch.Serve), c.runStack("photos", "pi", pi.Serve)
	operator, other := c.deviceWith(pb.Role_ROLE_OPERATOR), c.deviceWith(pb.Role_ROLE_OPERATOR)

	ticket, err := operator.ticket(t.Context(), notes, 8080)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := operator.open(t.Context(), ticket)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	c.echo(connection, notes)

	refuse := func(what string, from device, ticket *pb.CreateTicketResponse, reason string) {
		t.Helper()
		if connection, err := from.open(t.Context(), ticket); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v", what, err)
			if connection != nil {
				connection.Close()
			}
		}
	}
	refuse("another device", other, ticket, "another device")
	changed := func(old, new string) *pb.CreateTicketResponse {
		return &pb.CreateTicketResponse{
			AgentAddresses: ticket.GetAgentAddresses(), AgentPublicKey: ticket.GetAgentPublicKey(), Signature: ticket.GetSignature(),
			Ticket: []byte(strings.Replace(string(ticket.GetTicket()), old, new, 1)),
		}
	}
	refuse("another port", operator, changed("8080", "8081"), "did not sign")
	refuse("another workload", operator, changed(notes, photos), "did not sign")
	elsewhere, err := operator.ticket(t.Context(), photos, 8080)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere.AgentAddresses, elsewhere.AgentPublicKey = ticket.GetAgentAddresses(), ticket.GetAgentPublicKey()
	refuse("a workload of another node", operator, elsewhere, "no such workload")

	_, err = operator.ticket(t.Context(), notes, 70000)
	wantCode(t, "a wrong port", err, connect.CodeInvalidArgument)
	_, err = c.deviceWith(pb.Role_ROLE_VIEWER).ticket(t.Context(), notes, 8080)
	wantCode(t, "a viewer", err, connect.CodePermissionDenied)

	workload := c.workload("notes")
	target := &pb.Target{WorkloadId: notes, ExpectedGeneration: workload.GetGeneration()}
	if _, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target}})); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_STOPPED)
	refuse("a stopped workload", operator, ticket, "does not run")
	if c.workload("notes").GetSummary() != pb.Summary_SUMMARY_STOPPED {
		t.Error("a tunnel started a stopped workload")
	}
}

// TestTunnelWakesWorkload checks that an idle workload sleeps and that a connection wakes it.
func TestTunnelWakesWorkload(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	id := c.workload("notes").GetId()
	arch.Serve(id, answerWith(id))
	connection := c.openTunnel(c.admin, id)
	c.echo(connection, id)
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	time.Sleep(12 * time.Second)
	c.echo(connection, id) // an open tunnel keeps it awake
	connection.Close()
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	if calls := arch.Calls(); !slices.Equal(calls[len(calls)-3:], []string{"freeze", "thaw", "freeze"}) {
		t.Errorf("calls %q", calls)
	}
}

func TestKeepAwake(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	c.running("shop")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")+"    idle: { freeze_after: 10s }\n"); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	keepAwake := func(stack string, duration time.Duration) (*pb.KeepAwakeResponse, error) {
		response, err := c.admin.workloads().KeepAwake(t.Context(), connect.NewRequest(&pb.KeepAwakeRequest{
			Change: change(), WorkloadId: c.workload(stack).GetId(), Duration: durationpb.New(duration),
		}))
		if err != nil {
			return nil, err
		}
		return response.Msg, nil
	}
	lease, err := keepAwake("notes", time.Hour)
	if err != nil || time.Until(lease.GetUntil().AsTime()).Round(time.Minute) != time.Hour {
		t.Fatalf("%v, %v", lease, err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	time.Sleep(12 * time.Second)
	if workload := c.workload("notes"); workload.GetSummary() != pb.Summary_SUMMARY_RUNNING || workload.GetGeneration() != 1 {
		t.Errorf("%v", workload)
	}
	if end, err := keepAwake("notes", 0); err != nil || end.GetUntil() != nil {
		t.Errorf("%v, %v", end, err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_ASLEEP)
	if _, err := keepAwake("notes", 8*24*time.Hour); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("eight days: %v", err)
	}
	if _, err := keepAwake("shop", time.Hour); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a workload without idle: %v", err)
	}
}

// TestLostRightsEndTunnels checks that tunnels outlive the controller, but not the rights of their device.
func TestLostRightsEndTunnels(t *testing.T) {
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	id := c.runStack("notes", "arch", arch.Serve)
	key, demotedKey := newKey(t), newKey(t)
	revokedID, err := enroll(c, key, c.invite(pb.Role_ROLE_OPERATOR, true))
	if err != nil {
		t.Fatal(err)
	}
	demotedID, err := enroll(c, demotedKey, c.invite(pb.Role_ROLE_OPERATOR, true))
	if err != nil {
		t.Fatal(err)
	}
	kept, revoked, demoted := c.openTunnel(c.admin, id), c.openTunnel(c.device(key), id), c.openTunnel(c.device(demotedKey), id)

	c.stop()
	for _, connection := range []net.Conn{kept, revoked, demoted} {
		c.echo(connection, id)
	}
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.admin.identities().Revoke(t.Context(), connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: revokedID})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: demotedID, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_OPERATOR}})); err != nil {
		t.Fatal(err)
	}
	for _, connection := range []net.Conn{revoked, demoted} {
		connection.SetDeadline(time.Now().Add(15 * time.Second))
		if _, err := connection.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
			t.Errorf("the tunnel is still open: %v", err)
		}
	}
	c.echo(kept, id)
}

// commandLine is a built `fk` on a device of its own.
type commandLine struct {
	*cluster
	program, home, deviceID string
}

func (c *cluster) commandLine(role pb.Role) commandLine {
	c.Helper()
	result := commandLine{cluster: c, program: filepath.Join(c.TempDir(), "it's 100% fk"), home: c.TempDir()}
	if output, err := exec.Command("go", "build", "-o", result.program, "../cmd/firekeeper").CombinedOutput(); err != nil {
		c.Fatalf("%v: %s", err, output)
	}
	key, err := identity.CreateKey(filepath.Join(result.home, "device.key"))
	if err != nil {
		c.Fatal(err)
	}
	if result.deviceID, err = enroll(c, key, c.invite(role, true)); err != nil {
		c.Fatal(err)
	}
	if err := (remote.Controller{Addresses: c.configuration.Listen, PublicKey: c.controllerKey}).Save(filepath.Join(result.home, "controller.json")); err != nil {
		c.Fatal(err)
	}
	return result
}

func (l commandLine) command(arguments ...string) *exec.Cmd {
	return l.commandWithin(30*time.Second, arguments...)
}

func (l commandLine) commandWithin(limit time.Duration, arguments ...string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(l.Context(), limit)
	l.Cleanup(cancel)
	command := exec.CommandContext(ctx, l.program, arguments...)
	command.WaitDelay = time.Second
	command.Env = append(os.Environ(), "FIREKEEPER_HOME="+l.home)
	return command
}

func TestForwardCommand(t *testing.T) {
	c := newCluster(t)
	arch, _ := c.addNode("arch")
	id := c.runStack("notes", "arch", arch.Serve)
	line := c.commandLine(pb.Role_ROLE_OPERATOR)

	forward := line.command("forward", "notes/web", fmt.Sprintf("%d:8080", freePort(t)))
	output, err := forward.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := forward.Start(); err != nil {
		t.Fatal(err)
	}
	first, err := bufio.NewReader(output).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address, _, _ := strings.Cut(first, " ")
	for range 3 {
		connection, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		c.echo(connection, id)
		connection.Close()
	}
	forward.Process.Signal(os.Interrupt)
	if err := forward.Wait(); err != nil {
		t.Errorf("the end of forward: %v", err)
	}

	arch.Serve(id, nil)
	if output, err := line.command("forward", "notes/web", "8080").CombinedOutput(); err == nil || !strings.Contains(string(output), "refused") {
		t.Errorf("a closed port: %v, %s", err, output)
	}
	if output, err := line.command("ssh", "notes/web").CombinedOutput(); err == nil || !strings.Contains(string(output), "no ssh section") {
		t.Errorf("no ssh section: %v, %s", err, output)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// TestSSHCommand runs the real ssh program against a real SSH server behind a fake workload.
func TestSSHCommand(t *testing.T) {
	const server = "/usr/sbin/sshd"
	if _, err := os.Stat(server); err != nil {
		t.Skip("this host has no SSH server program")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	for _, name := range []string{"host", "client"} {
		if output, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(directory, name)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	configuration := filepath.Join(directory, "sshd_config")
	address := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	text := fmt.Sprintf("ListenAddress %[1]s\nHostKey %[2]s/host\nAuthorizedKeysFile %[2]s/client.pub\nStrictModes no\nUsePAM no\nPidFile none\n", address, directory)
	if err := os.WriteFile(configuration, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	daemon := exec.CommandContext(t.Context(), server, "-D", "-e", "-f", configuration)
	daemon.Stderr = t.Output()
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}

	c := newCluster(t)
	arch, _ := c.addNode("arch")
	manifest := manifestOf("notes", "arch", "web:1") + "    ssh: { user: " + me.Username + ", port: 2222 }\n"
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	id := c.workload("notes").GetId()
	arch.Serve(id, func(connection net.Conn) {
		workload, err := net.Dial("tcp", address)
		if err != nil {
			connection.Close()
			return
		}
		tunnel.Join(connection, workload)
	})
	line := c.commandLine(pb.Role_ROLE_OPERATOR)
	known := filepath.Join(directory, "known_hosts")
	ssh := func(remoteCommand ...string) *exec.Cmd {
		options := []string{"ssh", "notes/web", "--", "-F", "/dev/null", "-i", filepath.Join(directory, "client"), "-o", "UserKnownHostsFile=" + known, "-o", "BatchMode=yes"}
		return line.command(append(options, remoteCommand...)...)
	}

	if output, err := ssh("true").CombinedOutput(); err == nil || !strings.Contains(string(output), "Host key verification failed") {
		t.Fatalf("an unknown host key: %v, %s", err, output)
	}
	hostKey, err := os.ReadFile(filepath.Join(directory, "host.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(known, append([]byte("firekeeper-"+id+" "), hostKey...), 0o600); err != nil {
		t.Fatal(err)
	}
	command := ssh("cat; exit 7")
	command.Stdin = strings.NewReader("through the tunnel")
	command.Stderr = t.Output()
	output, err := command.Output()
	if string(output) != "through the tunnel" || command.ProcessState.ExitCode() != 7 {
		t.Errorf("%q, %v", output, err)
	}
}
