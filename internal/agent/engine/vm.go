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
			bound[intent.VM.DomainUUID] = append(bound[intent.VM.DomainUUID], intent)
			uuids = append(uuids, intent.VM.DomainUUID)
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

func (e *Engine) callVM(ctx context.Context, decision planner.Decision) error {
	switch decision.Action {
	case planner.ActionStart:
		return e.vms.Start(ctx, decision.Target)
	case planner.ActionStop:
		return e.vms.Stop(ctx, decision.Target)
	case planner.ActionKill:
		return e.vms.Kill(ctx, decision.Target)
	}
	return fmt.Errorf("%w: %s is not a call for a VM", runtime.ErrRefused, decision.Action)
}
