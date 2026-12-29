package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// domain is what libvirt knows about the VM of one workload.
type domain struct {
	instances []model.Instance
	problem   string
}

// observeVMs returns the domains by workload ID. It does not call libvirt on a node without VMs.
func (e *Engine) observeVMs(ctx context.Context, workloads []store.Workload) (map[string]domain, error) {
	bound := map[string][]model.Intent{}
	var uuids []string
	for _, workload := range workloads {
		if intent := workload.Intent; intent.IsVM() && !workload.Finished {
			bound[intent.Domain()] = append(bound[intent.Domain()], intent)
			uuids = append(uuids, intent.Domain())
		}
	}
	domains := map[string]domain{}
	if len(uuids) == 0 {
		return domains, nil
	}
	if e.vms == nil {
		return nil, errors.New("agent.yaml names no libvirt socket")
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	instances, err := e.vms.List(ctx, uuids)
	if err != nil {
		return nil, err
	}
	for _, instance := range instances {
		for _, intent := range bound[instance.RuntimeID] {
			instance.WorkloadID = intent.WorkloadID
			problem := sharedProblem(intent, bound[instance.RuntimeID])
			if problem == "" {
				if problem, err = e.vms.Problem(ctx, instance.RuntimeID, intent.Volumes); err != nil {
					return nil, err
				}
			}
			domains[intent.WorkloadID] = domain{instances: []model.Instance{instance}, problem: problem}
		}
	}
	return domains, nil
}

// sharedProblem finds a second workload with the same domain. The two could want different states.
func sharedProblem(intent model.Intent, all []model.Intent) string {
	for _, other := range all {
		if other.WorkloadID != intent.WorkloadID && other.Desired != model.DesiredRemoved {
			return "the workload " + other.Stack + "/" + other.Name + " binds the same VM"
		}
	}
	return ""
}

func (e *Engine) callVM(ctx context.Context, intent model.Intent, decision planner.Decision) error {
	switch decision.Action {
	case planner.ActionCreate:
		disk, _, err := e.store.Disk(ctx, intent.DiskName())
		if err != nil {
			return err
		}
		return e.vms.Define(ctx, runtime.VMRequest{Intent: intent, Disk: intent.DiskName(), Base: disk.Base})
	case planner.ActionDelete:
		return e.vms.Undefine(ctx, decision.Target)
	case planner.ActionStart:
		return e.vms.Start(ctx, decision.Target)
	case planner.ActionStop:
		return e.vms.Stop(ctx, decision.Target)
	case planner.ActionKill:
		return e.vms.Kill(ctx, decision.Target)
	}
	return fmt.Errorf("%w: %s is not a call for a VM", runtime.ErrRefused, decision.Action)
}

// createDisk returns the checksum of the image that the disk of a new VM came from. A complete disk stays as it is.
func (e *Engine) createDisk(ctx context.Context, intent model.Intent) (string, error) {
	if e.vms == nil {
		return "", errors.New("agent.yaml names no libvirt socket")
	}
	name, image := intent.DiskName(), intent.VM.New.Image
	exists, err := e.vms.HasDisk(ctx, name)
	if err != nil {
		return "", err
	}
	disk, known, err := e.store.Disk(ctx, name)
	if err != nil {
		return "", err
	}
	complete := disk.SHA256 != ""
	switch {
	case exists && !known:
		return "", fmt.Errorf("%w: libvirt has a disk %s already, and Firekeeper did not create it", runtime.ErrRefused, name)
	case exists && complete && disk.Image != image:
		return "", fmt.Errorf("%w: the disk %s exists and comes from another image, %s. Use that image, or delete the disk", runtime.ErrRefused, name, disk.Image)
	case exists && complete:
		return disk.SHA256, e.checkUnused(ctx, disk.WorkloadID)
	case complete && disk.WorkloadID == intent.WorkloadID:
		return "", fmt.Errorf("%w: the disk %s of this VM is gone", runtime.ErrRefused, name)
	case exists:
		if err := e.vms.DeleteDisk(ctx, name); err != nil {
			return "", err
		}
	}
	select {
	case e.baseTurn <- struct{}{}:
		defer func() { <-e.baseTurn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	base, err := e.base(ctx, *intent.VM.New)
	if err != nil {
		return "", err
	}
	// The row must be saved before the disk exists, so the agent never takes the disk of another tool for its own.
	if err := e.store.SaveDisk(ctx, name, store.Disk{WorkloadID: intent.WorkloadID, Image: image, Base: base.Name}); err != nil {
		return "", err
	}
	return base.SHA256, e.vms.CreateDisk(ctx, runtime.DiskRequest{Name: name, Base: base.Name, Bytes: intent.VM.New.DiskBytes})
}

// checkUnused makes sure that two VMs never have the same disk.
func (e *Engine) checkUnused(ctx context.Context, workloadID string) error {
	domains, err := e.vms.List(ctx, []string{workloadID})
	if err == nil && len(domains) > 0 {
		return errors.New("an earlier VM still has this disk")
	}
	return err
}
