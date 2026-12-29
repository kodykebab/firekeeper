package tests

import (
	"net"
	"os"
	"slices"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/remote"
)

// TestHostNetBird needs a host with the interface of NetBird. FIREKEEPER_TEST_NETBIRD is its address.
func TestHostNetBird(t *testing.T) {
	address := os.Getenv("FIREKEEPER_TEST_NETBIRD")
	if address == "" {
		t.Skip("FIREKEEPER_TEST_NETBIRD is not set")
	}
	c := newCluster(t)
	_, port, _ := net.SplitHostPort(c.configuration.Listen[0])
	inNetBird := net.JoinHostPort(address, port)
	client, err := remote.Controller{Addresses: []string{inNetBird}, PublicKey: c.controllerKey}.Client(c.admin.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	away := device{c.admin.key, client}
	// The computer learns the address from the controller, so it needs no new invitation.
	c.waitLonger("the controller tells its address in NetBird", func() bool {
		answer, err := away.identities().WhoAmI(t.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
		return err == nil && answer.Header().Get(remote.TailnetHeader) == inNetBird
	})
	addresses, err := agent.Configuration{}.ListenAddresses(t.Context())
	if err != nil || !slices.Contains(addresses, net.JoinHostPort(address, "7444")) {
		t.Errorf("a node listens on %v, %v", addresses, err)
	}
}
