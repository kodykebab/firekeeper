package tests

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

// scrape reads the metrics with the usual checks of TLS, as Prometheus does.
func (c *cluster) scrape(directory string) (int, string) {
	c.Helper()
	certificate, err := tls.LoadX509KeyPair(filepath.Join(directory, "client.crt"), filepath.Join(directory, "client.key"))
	if err != nil {
		c.Fatal(err)
	}
	controller, err := os.ReadFile(filepath.Join(directory, "controller.crt"))
	if err != nil {
		c.Fatal(err)
	}
	authorities := x509.NewCertPool()
	authorities.AppendCertsFromPEM(controller)
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{
		ServerName: identity.ServerName, RootCAs: authorities, Certificates: []tls.Certificate{certificate},
	}}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 10 * time.Second}).Get("https://" + c.configuration.Listen[0] + remote.PrometheusPath)
	if err != nil {
		c.Fatal(err)
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		c.Fatal(err)
	}
	return response.StatusCode, string(text)
}

func TestPrometheus(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch")
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)

	home, directory := t.TempDir(), filepath.Join(t.TempDir(), "prometheus")
	content, err := c.admin.key.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "device.key"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (remote.Controller{Addresses: c.configuration.Listen, PublicKey: c.controllerKey}).Save(filepath.Join(home, "controller.json")); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(home, "fk")
	if output, err := exec.Command("go", "build", "-o", program, "../cmd/firekeeper").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for range 2 { // the second run continues with the same key
		command := exec.Command(program, "prometheus", directory)
		command.Env = append(os.Environ(), "FIREKEEPER_HOME="+home)
		if output, err := command.CombinedOutput(); err != nil || !strings.Contains(string(output), c.configuration.Listen[0]) {
			t.Fatalf("%v: %s", err, output)
		}
	}

	check := func(when string) {
		t.Helper()
		status, text := c.scrape(directory)
		for _, line := range []string{
			`firekeeper_node_state{node="arch",state="`,
			`firekeeper_workload_state{node="arch",workload="notes/web",id="` + c.lastID + `",state="`,
		} {
			if status != http.StatusOK || !strings.Contains(text, line) {
				t.Errorf("%s: %d\n%s", when, status, text)
			}
		}
	}
	check("the first scrape")
	c.stop()
	c.startController()
	check("after a restart of the controller")

	devices, err := c.admin.identities().List(t.Context(), connect.NewRequest(&pb.IdentityServiceListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var found []*pb.Device
	for _, device := range devices.Msg.GetDevices() {
		if device.GetName() == "prometheus" {
			found = append(found, device)
		}
	}
	if len(found) != 1 || len(found[0].GetGrants()) != 1 || found[0].GetGrants()[0].GetRole() != pb.Role_ROLE_VIEWER {
		t.Fatalf("the devices are %v", found)
	}
	id := found[0].GetId()
	onlyNotes := &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER, Stack: "notes"}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: onlyNotes})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: id, Grant: found[0].GetGrants()[0]})); err != nil {
		t.Fatal(err)
	}
	if status, text := c.scrape(directory); status != http.StatusForbidden || strings.Contains(text, "firekeeper_") {
		t.Errorf("with a role for one stack: %d %s", status, text)
	}
	if _, err := c.admin.identities().Revoke(t.Context(), connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}
	if status, text := c.scrape(directory); status != http.StatusUnauthorized || strings.Contains(text, "firekeeper_") {
		t.Errorf("after the device is revoked: %d %s", status, text)
	}
}
