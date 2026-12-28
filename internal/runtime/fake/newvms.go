package fake

import (
	"context"
	"fmt"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// ImageDigest is the checksum of every image.
const ImageDigest = "5f70bf18a086007016e948b04aed3b82103a36bea41755b6cddfaf10ace3c6ef"

// HasDisk implements runtime.VMs.
func (v *VMs) HasDisk(_ context.Context, name string) (bool, error) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	return v.disks[name], nil
}

// CreateDisk implements runtime.VMs.
func (v *VMs) CreateDisk(ctx context.Context, request runtime.DiskRequest) (string, error) {
	v.mutex.Lock()
	if v.disks[request.Name] {
		v.violate("the disk %s exists already", request.Name)
	}
	v.disks[request.Name] = true // also a failed download leaves a file
	v.mutex.Unlock()
	return ImageDigest, v.call(ctx, "disk", "", func() error { return nil })
}

// DeleteDisk implements runtime.VMs.
func (v *VMs) DeleteDisk(ctx context.Context, name string) error {
	return v.call(ctx, "delete disk", "", func() error {
		delete(v.disks, name)
		return nil
	})
}

// Define implements runtime.VMs.
func (v *VMs) Define(ctx context.Context, request runtime.VMRequest) error {
	uuid, wanted := request.Intent.Domain(), request.Intent.VM.New
	return v.call(ctx, "define", uuid, func() error {
		if !v.disks[request.Disk] {
			return fmt.Errorf("%w: the disk is gone", runtime.ErrRefused)
		}
		if old := v.domains[uuid]; old != nil && old.State != model.ObservedStopped {
			v.violate("%s changed while it was active", uuid)
		}
		v.domains[uuid] = &domain{Instance: model.Instance{
			RuntimeID: uuid, State: model.ObservedStopped, RawState: "shut off", MemoryBytes: wanted.MemoryBytes, Definition: wanted.Definition(),
		}}
		return nil
	})
}

// Undefine implements runtime.VMs.
func (v *VMs) Undefine(ctx context.Context, uuid string) error {
	return v.change(ctx, "undefine", uuid, func(target *domain) error {
		if target.State != model.ObservedStopped || target.Definition == "" {
			v.violate("%s was deleted while it was %s, with the definition %q", uuid, target.State, target.Definition)
		}
		delete(v.domains, uuid)
		return nil
	})
}

// SetDisk adds or removes a disk behind the back of the agent.
func (v *VMs) SetDisk(name string, exists bool) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	if exists {
		v.disks[name] = true
	} else {
		delete(v.disks, name)
	}
}

// Forget removes a domain, as another tool would.
func (v *VMs) Forget(uuid string) {
	v.mutex.Lock()
	delete(v.domains, uuid)
	v.mutex.Unlock()
	v.signal()
}
