package engine

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

const diskName = "notes.vm.qcow2"

// wantNewVM asks for a VM that the agent creates.
func (n *node) wantNewVM(change func(*model.Intent)) {
	n.t.Helper()
	n.wantNewVMNamed("vm", change)
}

func (n *node) wantNewVMNamed(name string, change func(*model.Intent)) {
	n.t.Helper()
	n.want(name, func(intent *model.Intent) {
		if intent.Container != nil {
			intent.Container, intent.SSH = nil, &model.SSH{User: "me", Port: 22}
			intent.VM = &model.VM{New: &model.NewVM{
				Image: "https://example.com/linux.qcow2", MemoryBytes: 1 << 30, CPUs: 1, DiskBytes: 8 << 30, Network: "default",
				Keys: []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop"},
			}}
			intent.StopTimeout = model.Duration(model.DefaultVMStopTimeout)
		}
		configuration := *intent.VM.New
		intent.VM = &model.VM{New: &configuration}
		change(intent)
	})
}

func inNewVMTest(t *testing.T, test func(*node)) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		test(n)
		n.checkRules()
	})
}

func (n *node) checkVMCalls(want ...string) {
	n.t.Helper()
	if calls := n.vms.Calls(); !slices.Equal(calls, want) {
		n.t.Fatalf("calls %q, want %q", calls, want)
	}
}

func TestNewVM(t *testing.T) {
	inNewVMTest(t, func(n *node) {
		n.wantNewVM(keep)
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		n.wantNewVM(func(intent *model.Intent) { intent.VM.New.MemoryBytes = 2 << 30 })
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		if vm := n.vms.Of("vm"); vm.MemoryBytes != 2<<30 {
			n.t.Errorf("memory %d", vm.MemoryBytes)
		}
		n.checkVMCalls("base", "disk", "define", "start", "stop", "define", "start")

		n.wantNewVM(stopped)
		time.Sleep(time.Second)
		n.wantNewVM(func(intent *model.Intent) { intent.VM.New.CPUs = 2 })
		time.Sleep(time.Second)
		n.checkVM(model.ObservedStopped, model.ReasonNone)
		n.wantNewVM(func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(time.Second)
		n.wantNewVM(func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
		time.Sleep(time.Second)
		n.checkVMCalls("base", "disk", "define", "start", "stop", "define", "start", "stop", "define", "start", "stop", "undefine")
		if exists, _ := n.vms.HasDisk(t.Context(), diskName); !exists || !n.status("vm").Converged {
			n.t.Errorf("disk %t, status %+v", exists, n.status("vm"))
		}
	})
}

// TestNewVMKillAtEachStep checks that each step can run a second time.
func TestNewVMKillAtEachStep(t *testing.T) {
	for _, call := range []string{"base", "disk", "define", "undefine"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				inNewVMTest(t, func(n *node) {
					killed := false
					n.vms.SetHook(moment, func(name string) {
						if name == call && !killed {
							killed = true
							n.store.Close()
							n.cancel()
						}
					})
					if call == "undefine" {
						n.wantNewVM(keep)
						time.Sleep(time.Second)
						n.wantNewVM(func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
					} else {
						n.wantNewVM(keep)
					}
					<-n.done
					n.start()
					time.Sleep(time.Minute)
					if call == "undefine" {
						if !n.status("vm").Converged {
							n.t.Errorf("%+v", n.status("vm"))
						}
						return
					}
					n.checkVM(model.ObservedRunning, model.ReasonNone)
				})
			})
		}
	}
}

// TestNewVMKeepsItsDisk covers every case in which a disk exists, or is gone, for a reason that the agent must respect.
func TestNewVMKeepsItsDisk(t *testing.T) {
	t.Run("libvirt forgot the VM", func(t *testing.T) {
		inNewVMTest(t, func(n *node) {
			n.wantNewVM(keep)
			time.Sleep(time.Second)
			n.vms.Forget("vm")
			time.Sleep(time.Second)
			n.checkVM(model.ObservedRunning, model.ReasonNone)
			n.checkVMCalls("base", "disk", "define", "start", "define", "start")
		})
	})
	t.Run("the disk is gone", func(t *testing.T) {
		inNewVMTest(t, func(n *node) {
			n.wantNewVM(keep)
			time.Sleep(time.Second)
			n.vms.SetDisk(diskName, false)
			n.vms.Forget("vm")
			time.Sleep(time.Hour)
			n.checkVM(model.ObservedMissing, model.ReasonActionFailed)
			if slices.Contains(n.vms.Calls()[4:], "disk") {
				n.t.Errorf("the agent hid the loss with a new disk: %q", n.vms.Calls())
			}
		})
	})
	t.Run("the disk of another tool", func(t *testing.T) {
		inNewVMTest(t, func(n *node) {
			n.vms.SetDisk(diskName, true)
			n.wantNewVM(keep)
			time.Sleep(time.Hour)
			n.checkVM(model.ObservedMissing, model.ReasonActionFailed)
			if detail := n.status("vm").Detail; !strings.Contains(detail, "did not create it") {
				n.t.Errorf("detail %q", detail)
			}
			n.checkVMCalls()
		})
	})
	t.Run("a second VM with the name", func(t *testing.T) {
		inNewVMTest(t, func(n *node) {
			n.wantNewVM(keep)
			time.Sleep(time.Second)
			n.wantNewVM(func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
			time.Sleep(time.Second)
			n.wantNewVM(func(intent *model.Intent) { intent.WorkloadID, intent.Desired = "next", model.DesiredRunning })
			time.Sleep(time.Second)
			if vm := n.vms.Of("next"); vm.State != model.ObservedRunning {
				n.t.Errorf("%+v", vm)
			}
			n.checkVMCalls("base", "disk", "define", "start", "stop", "undefine", "define", "start")
		})
	})
}

func TestNewVMFailedDownload(t *testing.T) {
	inNewVMTest(t, func(n *node) {
		failures := 2
		n.vms.SetPlan(func(call string) fake.Outcome {
			if call == "base" && failures > 0 {
				failures--
				return fake.Outcome{LoseReply: true}
			}
			return fake.Outcome{}
		})
		n.wantNewVM(keep)
		time.Sleep(time.Minute)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		n.checkVMCalls("base", "delete disk", "base", "delete disk", "base", "disk", "define", "start")
	})
}

// TestVMsShareAnImage makes sure that an image is there as long as any disk needs it.
func TestVMsShareAnImage(t *testing.T) {
	const second, image = "notes.second.qcow2", "https://example.com/linux.qcow2"
	inNewVMTest(t, func(n *node) {
		create := func(name, image string) {
			n.t.Helper()
			n.wantNewVMNamed(name, func(intent *model.Intent) { intent.VM.New.Image = image })
		}
		restart := func() {
			n.stop()
			n.start()
			time.Sleep(time.Second)
		}
		bases := func(want int) {
			n.t.Helper()
			if saved, err := n.store.Bases(n.t.Context()); err != nil || len(saved) != want {
				n.t.Fatalf("the images are %+v, want %d, %v", saved, want, err)
			}
		}
		create("vm", image)
		create("second", image)
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		if calls := n.vms.Calls(); slices.Index(calls, "base") != 0 || slices.Contains(calls[1:], "base") {
			n.t.Errorf("two VMs with one image: %q", calls)
		}
		bases(1)

		// The disks of removed VMs still need the image, also after a restart and for a VM with another one.
		for _, id := range []string{"vm", "second"} {
			n.want(id, func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
		}
		time.Sleep(time.Second)
		restart()
		create("third", "https://example.com/other.qcow2")
		time.Sleep(time.Second)
		bases(2)
		n.vms.SetDisk(diskName, false)
		restart()
		bases(2)
		n.vms.SetDisk(second, false)
		restart()
		bases(1)
	})
}
