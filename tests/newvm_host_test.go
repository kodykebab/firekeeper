package tests

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/crypto/ssh"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/runtime/libvirt"
)

// newVM is a real VM that the agent creates from a cloud image.
type newVM struct {
	*host
	key    ssh.Signer
	driver *libvirt.Driver
}

func (h *newVM) want(memory string) {
	h.Helper()
	h.applyWorkloads("", h.workload("lab", memory))
}

func (h *newVM) workload(name, memory string) string {
	return fmt.Sprintf("  %s:\n    vm: { image: debian-13, memory: %s, disk: 4Gi, network: %s, keys: [%q] }\n    ssh: { user: me }\n    health: { tcp: 22 }\n",
		name, memory, os.Getenv("FIREKEEPER_TEST_NETWORK"), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(h.key.PublicKey()))))
}

// run runs a command in the VM through a tunnel.
func (h *newVM) run(id, text string) (string, error) {
	ticket, err := h.admin.ticket(h.Context(), id, 22)
	if err != nil {
		return "", err
	}
	tunnel, err := h.admin.open(h.Context(), ticket)
	if err != nil {
		return "", err
	}
	defer tunnel.Close()
	tunnel.SetDeadline(time.Now().Add(20 * time.Second))
	connection, channels, requests, err := ssh.NewClientConn(tunnel, "lab", &ssh.ClientConfig{
		User: "me", Auth: []ssh.AuthMethod{ssh.PublicKeys(h.key)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		return "", err
	}
	session, err := ssh.NewClient(connection, channels, requests).NewSession()
	if err != nil {
		return "", err
	}
	output, err := session.CombinedOutput(text)
	return strings.TrimSpace(string(output)), err
}

func (h *newVM) waitForAnswer(id, command, want string) {
	h.Helper()
	var answer string
	var err error
	defer func() {
		if h.Failed() {
			h.Logf("the last answer of %q: %q, %v", command, answer, err)
		}
	}()
	h.waitUntil("the answer of "+command, time.Now().Add(3*time.Minute), func() bool {
		answer, err = h.run(id, command)
		return err == nil && answer == want
	})
}

// TestHostNewVM creates a VM, changes its memory and removes it. It downloads a cloud image.
func TestHostNewVM(t *testing.T) {
	socket := os.Getenv("FIREKEEPER_TEST_LIBVIRT")
	if socket == "" || os.Getenv("FIREKEEPER_TEST_NETWORK") == "" {
		t.Skip("FIREKEEPER_TEST_LIBVIRT or FIREKEEPER_TEST_NETWORK is not set")
	}
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	h := &newVM{newHost(t), key, libvirt.New(socket)}
	disk, twinDisk := h.name+".lab.qcow2", h.name+"-twin.twin.qcow2"
	twin := ""
	h.want("512Mi")
	id := h.only().GetId()
	t.Cleanup(func() {
		h.kill()
		for _, id := range []string{id, twin} {
			h.driver.Kill(context.Background(), id)
			h.driver.Undefine(context.Background(), id)
		}
		bases, err := h.driver.UsedBases(context.Background())
		if err != nil {
			t.Error(err)
		}
		for _, name := range append([]string{disk, twinDisk}, bases...) {
			if err := h.driver.DeleteDisk(context.Background(), name); err != nil {
				t.Error(err)
			}
		}
	})
	// The agent dies during the download, which then starts again.
	time.Sleep(3 * time.Second)
	h.kill()
	h.start()
	h.waitUntil("the VM runs", time.Now().Add(5*time.Minute), func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_RUNNING })
	h.waitForAnswer(id, "hostname; whoami; sudo id -u; echo kept > kept", "lab\nme\n0")
	h.waitForAnswer(id, "test $(df --output=size -BM / | tail -1 | tr -d ' M') -gt 3500 && echo large", "large")

	h.want("640Mi")
	h.waitForAnswer(id, "cat kept; test $(awk '/MemTotal/ {print $2}' /proc/meminfo) -gt 540000 && echo more", "kept\nmore")
	h.waitFor("the VM is healthy", func() bool { return h.only().GetStatus().GetHealth() == pb.Health_HEALTH_HEALTHY })

	// A second VM with the same image needs no download, and it outlives the first one.
	if _, err := h.apply(h.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: "+h.name+"-twin\nnode: arch\nworkloads:\n"+h.workload("twin", "512Mi")); err != nil {
		t.Fatal(err)
	}
	twin = h.stack(h.name + "-twin").GetWorkloads()[0].GetId()
	h.waitForAnswer(twin, "hostname; test -e kept || echo empty", "twin\nempty")
	bases, err := h.driver.UsedBases(t.Context())
	if err != nil || len(bases) != 2 || bases[0] != bases[1] {
		t.Errorf("the disks need the images %q, %v", bases, err)
	}

	stack := h.stack(h.name)
	if _, err := h.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: h.name, Revision: stack.GetRevision()})); err != nil {
		t.Fatal(err)
	}
	h.waitUntil("the stack is gone", time.Now().Add(2*time.Minute), func() bool {
		_, err := h.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: h.name}))
		return connect.CodeOf(err) == connect.CodeNotFound
	})
	if instances, err := h.driver.List(t.Context(), []string{id}); err != nil || len(instances) != 0 {
		t.Errorf("the domain is left over: %+v, %v", instances, err)
	}
	if exists, err := h.driver.HasDisk(t.Context(), disk); err != nil || !exists {
		t.Errorf("the disk is gone: %v", err)
	}
	h.waitForAnswer(twin, "sudo cat /etc/shadow > /dev/null && echo 3 | sudo tee /proc/sys/vm/drop_caches && sudo md5sum /usr/bin/* > /dev/null && echo reads", "3\nreads")
	// The next start needs the right to read the image again. The first boot is complete only when cloud-init ends.
	h.waitForAnswer(twin, "sudo cloud-init status --wait > /dev/null; echo complete", "complete")
	h.driver.Kill(t.Context(), twin)
	h.waitForAnswer(twin, "test $(cut -d. -f1 /proc/uptime) -lt 100 && echo again", "again")
	if left, _ := exec.Command("virsh", "vol-list", "firekeeper").CombinedOutput(); strings.Contains(string(left), h.name+".lab.seed") {
		t.Errorf("volumes:\n%s", left)
	}
}
