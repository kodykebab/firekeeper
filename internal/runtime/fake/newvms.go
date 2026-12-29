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

// CreateBase implements runtime.VMs.
func (v *VMs) CreateBase(ctx context.Context, request runtime.BaseRequest) (string, error) {
	v.mutex.Lock()
	if v.disks[request.Name] {
		v.violate("the image %s exists already", request.Name)
	}
	v.disks[request.Name] = true // also a failed download leaves a file
	v.mutex.Unlock()
	return ImageDigest, v.call(ctx, "base", "", func() error { return nil })
}

// UsedBases implements runtime.VMs.
func (v *VMs) UsedBases(context.Context) (names []string, err error) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	for disk, base := range v.bases {
		if v.disks[disk] {
			names = append(names, base)
		}
	}
	return names, nil
}

// CreateDisk implements runtime.VMs.
func (v *VMs) CreateDisk(ctx context.Context, request runtime.DiskRequest) error {
	return v.call(ctx, "disk", "", func() error {
		if v.disks[request.Name] {
			v.violate("the disk %s exists already", request.Name)
		}
		if !v.disks[request.Base] {
			return fmt.Errorf("%w: the image is gone", runtime.ErrRefused)
		}
		v.disks[request.Name], v.bases[request.Name] = true, request.Base
		return nil
	})
}

// DeleteDisk implements runtime.VMs.
func (v *VMs) DeleteDisk(ctx context.Context, name string) error {
	return v.call(ctx, "delete disk", "", func() error {
		for disk, base := range v.bases {
			if base == name && v.disks[disk] {
				v.violate("the disk %s lost its image %s", disk, name)
			}
		}
		delete(v.disks, name)
		return nil
	})
}

// Define implements runtime.VMs.
func (v *VMs) Define(ctx context.Context, request runtime.VMRequest) error {
	uuid, wanted := request.Intent.Domain(), request.Intent.VM.New
	return v.call(ctx, "define", uuid, func() error {
		if v.bases[request.Disk] != request.Base {
			v.violate("the disk %s has another image than %q", request.Disk, request.Base)
		}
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
