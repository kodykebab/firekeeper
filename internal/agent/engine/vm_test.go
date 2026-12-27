package engine

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

const domainUUID = "f17e0000-0000-4000-8000-000000000001"

// wantVM binds the test domain to the workload "vm".
func (n *node) wantVM(change func(*model.Intent)) {
	n.t.Helper()
	n.want("vm", func(intent *model.Intent) {
		intent.Container, intent.VM = nil, &model.VM{DomainUUID: domainUUID}
		intent.StopTimeout = model.Duration(model.DefaultVMStopTimeout)
		change(intent)
	})
}

func (n *node) resolve(name string) {
	n.t.Helper()
	operation := n.status(name).Operation
	n.want(name, func(intent *model.Intent) { intent.ResolveOperation = operation })
}

// inVMTest runs a test with one node and one domain that is shut off.
func inVMTest(t *testing.T, test func(*node)) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t)
		defer func() { n.stop() }()
		n.vms.Define(domainUUID)
		test(n)
		n.checkRules()
	})
}

func (n *node) checkVM(state model.ObservedState, reason model.Reason) {
	n.t.Helper()
	status := n.status("vm")
	if status.State != state || status.Reason != reason || status.Converged != (reason == model.ReasonNone) {
		n.t.Fatalf("status %+v, want %s %q", status, state, reason)
	}
}

func TestVMStartRestartStopRemove(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		n.vms.Set(domainUUID, model.ObservedStopped, "")
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		n.wantVM(func(intent *model.Intent) { intent.Restart++ })
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		if calls := n.vms.Calls(); !slices.Equal(calls, []string{"start", "start", "stop", "start"}) {
			n.t.Fatalf("calls %q", calls)
		}
		n.wantVM(stopped)
		time.Sleep(time.Second)
		n.checkVM(model.ObservedStopped, model.ReasonNone)
		n.wantVM(func(intent *model.Intent) { intent.Desired = model.DesiredRunning })
		time.Sleep(time.Second)
		n.wantVM(func(intent *model.Intent) { intent.Desired = model.DesiredRemoved })
		time.Sleep(time.Second)
		if vm := n.vms.Of(domainUUID); vm.State != model.ObservedRunning || !n.status("vm").Converged {
			n.t.Errorf("the end of management changed the VM: %+v", vm)
		}
	})
}

// TestVMKillAtEachStep covers acceptance test A05 for VMs. The agent never repeats a call.
func TestVMKillAtEachStep(t *testing.T) {
	for _, call := range []string{"start", "stop"} {
		for _, moment := range []string{"before", "after"} {
			t.Run(moment+" "+call, func(t *testing.T) {
				inVMTest(t, func(n *node) { n.killAtVMCall(call, moment) })
			})
		}
	}
}

func (n *node) killAtVMCall(call, moment string) {
	killed := false
	hook := func(name string) {
		if name == call && !killed {
			killed = true
			n.store.Close()
			n.cancel()
		}
	}
	n.vms.SetHook(moment, hook)
	target, desired := model.ObservedRunning, keep
	if call == "stop" {
		n.wantVM(keep)
		time.Sleep(time.Second)
		target, desired = model.ObservedStopped, stopped
	}
	n.wantVM(desired)
	<-n.done
	checkOpenOperation(n.t, n.path, call)
	calls := len(n.vms.Calls())
	n.start()
	time.Sleep(time.Hour)
	n.checkVM(target, model.ReasonNone)
	if after := len(n.vms.Calls()); after != calls {
		n.t.Fatalf("the agent repeated the call: %q", n.vms.Calls())
	}
}

// TestVMLostCall covers the case that a call may have run, but has no visible effect.
func TestVMLostCall(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.vms.SetIgnoreStop(domainUUID, true)
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.vms.SetPlan(func(call string) fake.Outcome { return fake.Outcome{LoseReply: call == "stop"} })
		n.wantVM(stopped)
		time.Sleep(time.Hour)
		n.checkVM(model.ObservedRunning, model.ReasonOperationUnknown)
		if calls := n.vms.Calls(); !slices.Equal(calls, []string{"start", "stop"}) {
			n.t.Fatalf("calls %q", calls)
		}
		n.vms.SetPlan(nil)
		n.vms.Set(domainUUID, model.ObservedStopped, "") // the guest obeys late
		time.Sleep(time.Second)
		n.checkVM(model.ObservedStopped, model.ReasonNone)
	})
}

func TestVMResolvedOperation(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.vms.SetPlan(func(call string) fake.Outcome { return fake.Outcome{LoseReply: call == "start"} })
		crashed := false
		n.vms.SetHook("after", func(string) {
			if !crashed {
				crashed = true
				n.vms.Set(domainUUID, model.ObservedStopped, "")
			}
		})
		n.wantVM(keep)
		time.Sleep(time.Hour)
		n.checkVM(model.ObservedStopped, model.ReasonOperationUnknown)
		n.vms.SetPlan(nil)
		n.resolve("vm")
		time.Sleep(time.Minute)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
	})
}

// TestVMStopTimeout covers acceptance test A10 for VMs.
func TestVMStopTimeout(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.vms.SetIgnoreStop(domainUUID, true)
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.wantVM(stopped)
		time.Sleep(119 * time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonStopping)
		time.Sleep(2 * time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonStopTimeout)
		n.kill()
		n.start()
		time.Sleep(time.Hour)
		n.checkVM(model.ObservedRunning, model.ReasonStopTimeout)
		if calls := n.vms.Calls(); len(calls) != 13 {
			n.t.Fatalf("not one start and a request every ten seconds for two minutes: %q", calls)
		}
		n.vms.AllowForce(domainUUID)
		n.wantVM(func(intent *model.Intent) { intent.ForceStop = true })
		time.Sleep(time.Second)
		n.checkVM(model.ObservedStopped, model.ReasonNone)
	})
}

// TestVMLosesRequest covers a guest that still starts and does not hear the first shutdown request.
func TestVMLosesRequest(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.vms.SetIgnoreStop(domainUUID, true)
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.wantVM(func(intent *model.Intent) { intent.Restart++ })
		time.Sleep(15 * time.Second)
		n.kill()
		n.start()
		n.vms.SetIgnoreStop(domainUUID, false)
		time.Sleep(4 * time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonStopping)
		time.Sleep(2 * time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		if calls := n.vms.Calls(); !slices.Equal(calls, []string{"start", "stop", "stop", "stop", "start"}) {
			n.t.Fatalf("calls %q", calls)
		}
	})
}

func TestVMBlocks(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.vms.SetProblem(domainUUID, "autostart is on")
		n.wantVM(keep)
		time.Sleep(time.Minute)
		n.checkVM(model.ObservedStopped, model.ReasonDomainUnsafe)
		n.vms.SetProblem(domainUUID, "")
		time.Sleep(time.Second)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		n.vms.Set(domainUUID, model.ObservedPaused, "a disk error")
		for _, desired := range []func(*model.Intent){keep, stopped} {
			n.wantVM(desired)
			time.Sleep(time.Minute)
			n.checkVM(model.ObservedPaused, model.ReasonPaused)
		}
		n.wantVM(func(intent *model.Intent) { intent.VM.DomainUUID = "f17e0000-0000-4000-8000-00000000dead" })
		time.Sleep(time.Second)
		n.checkVM(model.ObservedMissing, model.ReasonDomainMissing)
		if calls := n.vms.Calls(); len(calls) != 1 {
			n.t.Errorf("calls %q", calls)
		}
	})
}

func TestTwoWorkloadsWithOneDomain(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.want("second", func(intent *model.Intent) {
			intent.Container, intent.VM, intent.Desired = nil, &model.VM{DomainUUID: domainUUID}, model.DesiredStopped
		})
		time.Sleep(time.Minute)
		if first, second := n.status("vm"), n.status("second"); first.Reason != model.ReasonDomainUnsafe || second.Reason != model.ReasonDomainUnsafe {
			n.t.Errorf("first %+v, second %+v", first, second)
		}
		if vm := n.vms.Of(domainUUID); vm.State != model.ObservedRunning {
			n.t.Errorf("%+v", vm)
		}
	})
}

// TestLibvirtOutage checks that each runtime can fail without an effect on the other one.
func TestLibvirtOutage(t *testing.T) {
	inVMTest(t, func(n *node) {
		n.wantVM(keep)
		time.Sleep(time.Second)
		n.vms.SetPlan(func(call string) fake.Outcome { return fake.Outcome{Refuse: call == "list"} })
		n.want("web", keep)
		time.Sleep(time.Minute)
		n.checkRunning("web")
		if status := n.status("vm"); status.State != model.ObservedUnknown || status.Converged {
			n.t.Errorf("%+v", status)
		}
		n.vms.SetPlan(nil)
		n.runtime.SetPlan(func(call string) fake.Outcome { return fake.Outcome{Refuse: call == "list"} })
		n.vms.Set(domainUUID, model.ObservedStopped, "")
		time.Sleep(time.Minute)
		n.checkVM(model.ObservedRunning, model.ReasonNone)
		if status := n.status("web"); status.State != model.ObservedUnknown {
			n.t.Errorf("%+v", status)
		}
	})
}
