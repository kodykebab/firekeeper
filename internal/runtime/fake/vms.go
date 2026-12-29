package fake

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// VMs implements runtime.VMs.
type VMs struct {
	recorder
	domains map[string]*domain
	disks   map[string]bool
	// bases maps a disk to the image that it needs.
	bases map[string]string
}

type domain struct {
	model.Instance
	problem    string
	ignoreStop bool
	allowKill  bool
	stopSentAt time.Time // in the current run
	service    func(net.Conn)
}

// NewVMs returns a libvirt without domains.
func NewVMs() *VMs {
	return &VMs{recorder: newRecorder(), domains: map[string]*domain{}, disks: map[string]bool{}, bases: map[string]string{}}
}

// Add makes a domain of another tool with 4 GiB of memory that is shut off.
func (v *VMs) Add(uuid string) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	v.domains[uuid] = &domain{Instance: model.Instance{RuntimeID: uuid, State: model.ObservedStopped, RawState: "shut off", MemoryBytes: 4 << 30}}
}

// List implements runtime.VMs.
func (v *VMs) List(_ context.Context, uuids []string) ([]model.Instance, error) {
	if outcome := v.outcome("list"); outcome.Refuse {
		return nil, runtime.ErrRefused
	}
	v.mutex.Lock()
	defer v.mutex.Unlock()
	var result []model.Instance
	for _, uuid := range uuids {
		if target := v.domains[uuid]; target != nil {
			result = append(result, target.Instance)
		}
	}
	return result, nil
}

// Problem implements runtime.VMs.
func (v *VMs) Problem(_ context.Context, uuid string, _ []model.Volume) (string, error) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	return v.domains[uuid].problem, nil
}

// Start implements runtime.VMs.
func (v *VMs) Start(ctx context.Context, uuid string) error {
	return v.change(ctx, "start", uuid, func(target *domain) error {
		if target.State != model.ObservedStopped {
			return fmt.Errorf("%w: the domain is already active", runtime.ErrRefused)
		}
		target.State, target.RawState, target.StartedAt, target.stopSentAt = model.ObservedRunning, "running", time.Now(), time.Time{}
		return nil
	})
}

// Stop implements runtime.VMs.
func (v *VMs) Stop(ctx context.Context, uuid string) error {
	return v.change(ctx, "stop", uuid, func(target *domain) error {
		if target.State != model.ObservedRunning {
			return fmt.Errorf("%w: the domain is not running", runtime.ErrRefused)
		}
		if time.Since(target.stopSentAt) < planner.ShutdownInterval {
			v.violate("%s got a second shutdown request too early", uuid)
		}
		target.stopSentAt = time.Now()
		if !target.ignoreStop {
			target.State, target.RawState = model.ObservedStopped, "shut off"
		}
		return nil
	})
}

// Kill implements runtime.VMs.
func (v *VMs) Kill(ctx context.Context, uuid string) error {
	return v.change(ctx, "kill", uuid, func(target *domain) error {
		if !target.allowKill {
			v.violate("%s was killed without a request", uuid)
		}
		target.State, target.RawState = model.ObservedStopped, "shut off"
		return nil
	})
}

func (v *VMs) change(ctx context.Context, name, uuid string, effect func(*domain) error) error {
	return v.call(ctx, name, uuid, func() error {
		target := v.domains[uuid]
		if target == nil {
			return fmt.Errorf("%w: no domain with this UUID", runtime.ErrRefused)
		}
		if target.problem != "" {
			v.violate("%s of the unsafe domain %s", name, uuid)
		}
		return effect(target)
	})
}

// Dial implements runtime.VMs.
func (v *VMs) Dial(_ context.Context, uuid string, _ uint16) (net.Conn, error) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	target := v.domains[uuid]
	if target == nil || target.State != model.ObservedRunning || target.service == nil {
		return nil, errors.New("connection refused")
	}
	client, server := net.Pipe()
	go target.service(server)
	return client, nil
}

// Set puts a domain into a state, as another tool or a fault would.
func (v *VMs) Set(uuid string, state model.ObservedState, reason string) {
	v.outside(uuid, func(target *domain) { target.State, target.RawState, target.Reason = state, string(state), reason })
}

// SetProblem makes a domain unsafe, or safe again with "".
func (v *VMs) SetProblem(uuid, problem string) {
	v.outside(uuid, func(target *domain) { target.problem = problem })
}

// SetIgnoreStop makes a domain ignore shutdown requests, or obey them again.
func (v *VMs) SetIgnoreStop(uuid string, ignore bool) {
	v.outside(uuid, func(target *domain) { target.ignoreStop = ignore })
}

// AllowForce notes that the user asked for a forced stop.
func (v *VMs) AllowForce(uuid string) {
	v.outside(uuid, func(target *domain) { target.allowKill = true })
}

// Serve sets what answers connections to the domain.
func (v *VMs) Serve(uuid string, service func(net.Conn)) {
	v.outside(uuid, func(target *domain) { target.service = service })
}

func (v *VMs) outside(uuid string, apply func(*domain)) {
	v.mutex.Lock()
	apply(v.domains[uuid])
	v.mutex.Unlock()
	v.signal()
}

// Of returns the current state of a domain.
func (v *VMs) Of(uuid string) model.Instance {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	return v.domains[uuid].Instance
}
