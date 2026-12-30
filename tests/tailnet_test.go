package tests

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// tailnetAddresses returns what the owner of the directory knows about the controller in the tailnet.
func tailnetAddresses(t *testing.T, directory string) []string {
	t.Helper()
	controller, err := remote.Load(filepath.Join(directory, "controller.json"))
	if err != nil {
		t.Fatal(err)
	}
	return controller.TailnetAddresses
}

// leaveHome moves the controller to another address in the LAN, which only this test knows.
func (c *cluster) leaveHome() {
	c.Helper()
	c.stop()
	c.configuration.Listen = []string{c.reserveAddress()}
	c.startController()
	c.admin = c.device(c.admin.key)
}

// TestNodeInTailnet covers a node that leaves the LAN, and then its key on another machine.
func TestNodeInTailnet(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	directory := filepath.Join(t.TempDir(), "laptop")
	c.enroll("laptop", directory)
	stop := c.startAgent(directory, fake.New())
	c.waitForNode("laptop", pb.Connectivity_CONNECTIVITY_ONLINE)
	if known := tailnetAddresses(t, directory); len(known) != 0 {
		t.Errorf("before the connection: %q", known)
	}
	c.connectTailnet()
	c.waitFor("the node knows the tailnet", func() bool { return slices.Equal(tailnetAddresses(t, directory), []string{c.tailnet.api}) })

	c.tailnet.moveTo(store.Machine{ID: "n1", Name: "laptop.example.ts.net"})
	c.leaveHome()
	c.waitForNode("laptop", pb.Connectivity_CONNECTIVITY_ONLINE)

	stop()
	c.tailnet.moveTo(store.Machine{ID: "n2", Name: "thief.example.ts.net"})
	stop = c.startAgent(directory, fake.New())
	var node *pb.Node
	c.waitFor("the other machine is refused", func() bool {
		response, err := c.admin.nodes().Get(t.Context(), connect.NewRequest(&pb.NodeServiceGetRequest{Id: "laptop"}))
		if err != nil {
			t.Fatal(err)
		}
		node = response.Msg.GetNode()
		return node.GetRefusedMachine() == "thief.example.ts.net"
	})
	if node.GetConnectivity() == pb.Connectivity_CONNECTIVITY_ONLINE {
		t.Error("the other machine is online")
	}
	if _, err := c.admin.nodes().Approve(t.Context(), connect.NewRequest(&pb.NodeServiceApproveRequest{Change: change(), Id: node.GetId(), Fingerprint: node.GetFingerprint()})); err != nil {
		t.Fatal(err)
	}
	if node = c.waitForNode("laptop", pb.Connectivity_CONNECTIVITY_ONLINE); node.GetRefusedMachine() != "" {
		t.Errorf("after the approval: %v", node)
	}

	if _, err := pbconnect.NewTailnetServiceClient(c.admin.http, remote.URL).Disconnect(t.Context(), connect.NewRequest(&pb.DisconnectRequest{})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the node forgets the tailnet", func() bool { return len(tailnetAddresses(t, directory)) == 0 })
	stop()
}

// TestMachineUnknown covers a tailnet that cannot say who calls.
func TestMachineUnknown(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	directory := filepath.Join(t.TempDir(), "laptop")
	c.connectTailnet()
	c.enroll("laptop", directory)
	c.leaveHome()
	refused := make(chan struct{}, 100)
	c.startAgent(directory, fake.New(), func(options *agent.Options) {
		options.Log = slog.New(slog.NewTextHandler(writeFunc(func(line []byte) {
			if bytes.Contains(line, []byte("cannot check the Tailscale machine")) {
				refused <- struct{}{}
			}
		}), nil))
	})
	select {
	case <-refused:
	case <-time.After(20 * time.Second):
		t.Fatal("the node was not refused")
	}
	c.tailnet.moveTo(store.Machine{ID: "n1", Name: "laptop.example.ts.net"})
	c.waitForNode("laptop", pb.Connectivity_CONNECTIVITY_ONLINE)
}

// TestCommandInTailnet covers a device that leaves the LAN. It learns the address from an ordinary command.
func TestCommandInTailnet(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.connectTailnet()
	line := c.commandLine(pb.Role_ROLE_VIEWER)
	if output, err := line.command("status").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if known := tailnetAddresses(t, line.home); !slices.Equal(known, []string{c.tailnet.api}) {
		t.Errorf("after the first command: %q", known)
	}
	c.leaveHome()
	if output, err := line.command("status").CombinedOutput(); err != nil {
		t.Errorf("away from home: %v: %s", err, output)
	}
}

type writeFunc func([]byte)

func (w writeFunc) Write(data []byte) (int, error) { w(data); return len(data), nil }
