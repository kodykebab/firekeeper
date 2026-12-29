package tests

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// TestVMStack binds an existing VM, connects to it and gives it back.
func TestVMStack(t *testing.T) {
	const uuid = "f17e0000-0000-4000-8000-000000000001"
	c := newCluster(t)
	vms := fake.NewVMs()
	vms.Add(uuid)
	c.vms = vms
	c.addNode("arch")
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: lab\nnode: arch\nworkloads:\n  devbox:\n    vm: { domain: " + strings.ToUpper(uuid) + " }\n    ssh: { user: dev }\n"
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("lab", pb.Summary_SUMMARY_RUNNING)
	workload := c.workload("lab")
	if workload.GetSshUser() != "dev" || workload.GetSshPort() != 22 {
		t.Errorf("ssh: %v", workload)
	}
	// The VM has 4 GiB, and the node has 8 GiB.
	_, err := c.apply(c.admin, strings.Replace(manifestOf("notes", "arch", "web:1"), "64Mi", "4Gi", 1))
	wantCode(t, "too much memory", err, connect.CodeInvalidArgument)
	if text := err.Error(); !strings.Contains(text, "containers need 4096 MiB, its VMs 4096 MiB") {
		t.Errorf("the refusal is %q", text)
	}
	vms.Serve(uuid, answerWith(workload.GetId()))
	c.echo(c.openTunnel(c.admin, workload.GetId()), workload.GetId())

	vms.Set(uuid, model.ObservedPaused, "libvirt reports paused: a disk error")
	c.waitForSummary("lab", pb.Summary_SUMMARY_BLOCKED)
	if detail := c.workload("lab").GetStatus().GetDetail(); !strings.Contains(detail, "a disk error") {
		t.Errorf("the reason is %q", detail)
	}
	vms.Set(uuid, model.ObservedRunning, "")
	c.waitForSummary("lab", pb.Summary_SUMMARY_RUNNING)

	stack, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "lab"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "lab", Revision: stack.Msg.GetStack().GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the stack is gone", func() bool {
		_, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "lab"}))
		return connect.CodeOf(err) == connect.CodeNotFound
	})
	if vm := vms.Of(uuid); vm.State != model.ObservedRunning || len(vms.Calls()) != 1 || len(vms.Violations()) != 0 {
		t.Errorf("vm %+v, calls %q, violations %q", vm, vms.Calls(), vms.Violations())
	}
}

// TestNewVMStack creates a VM and refuses the changes that would need a new disk.
func TestNewVMStack(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop"
	c := newCluster(t)
	vms := fake.NewVMs()
	c.vms = vms
	c.addNode("arch")
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: lab\nnode: arch\nworkloads:\n  box:\n    vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"" + key + "\"] }\n    ssh: { user: me }\n"
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("lab", pb.Summary_SUMMARY_RUNNING)
	if box := c.workload("lab"); !strings.HasSuffix(box.GetImage(), "/debian-13-genericcloud-amd64.qcow2") || box.GetMemoryBytes() != 1<<30 {
		t.Errorf("the view is %v", box)
	}
	for name, change := range map[string][2]string{
		"another image":   {"debian-13", "arch"},
		"a smaller disk":  {"8Gi", "4Gi"},
		"too much memory": {"1Gi", "16Gi"},
		"another VM":      {"{ image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"" + key + "\"] }", "{ domain: f17e0000-0000-4000-8000-000000000001 }"},
	} {
		_, err := c.apply(c.admin, strings.Replace(manifest, change[0], change[1], 1))
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
	c.addNode("attic", func(options *agent.Options) { options.VMs, options.Host.MemoryBytes = nil, 64<<30 })
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	if plan, err := c.plan(c.admin, strings.NewReplacer("node: arch\n", "", "name: lab", "name: anywhere").Replace(manifest)); err != nil || plan.GetNode() != "arch" {
		t.Errorf("a new VM needs a node with libvirt: %v, %v", plan, err)
	}
	planned, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: strings.Replace(manifest, "1Gi", "2Gi", 1)}))
	if err != nil {
		t.Fatal(err)
	}
	if warnings := planned.Msg.GetStacks()[0].GetWarnings(); len(warnings) != 1 || !strings.Contains(warnings[0], "restarts to get its new settings") {
		t.Errorf("warnings %q", warnings)
	}
	if violations := vms.Violations(); len(violations) != 0 {
		t.Errorf("violations %q", violations)
	}
}
