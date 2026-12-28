package controller

import (
	"slices"

	"github.com/kodykebab/firekeeper/internal/model"
)

// checkVMChange refuses the changes that would need a new disk.
func checkVMChange(old, wanted model.Intent) error {
	if !old.IsVM() {
		return nil
	}
	name := wanted.Stack + "/" + wanted.Name
	if old.VM.DomainUUID != wanted.VM.DomainUUID && (old.CreatesVM() || wanted.CreatesVM()) {
		return invalid("%s cannot change between an existing VM and a new one. Run `fk rm %s` first", name, name)
	}
	if !old.CreatesVM() {
		return nil
	}
	before, after := old.VM.New, wanted.VM.New
	switch {
	case before.Image != after.Image || before.SHA256 != after.SHA256:
		return invalid("%s keeps its image %s, because a new image would need a new disk. Use another workload name for a new VM", name, before.Image)
	case after.DiskBytes < before.DiskBytes:
		return invalid("the disk of %s has %d MiB, and it cannot become smaller", name, before.DiskBytes>>20)
	}
	return nil
}

// vmWarning tells what a change means for a VM that Firekeeper created.
func vmWarning(old, wanted model.Intent) string {
	switch {
	case !old.CreatesVM() || !wanted.CreatesVM():
		return ""
	case old.SSH.User != wanted.SSH.User || !slices.Equal(old.VM.New.Keys, wanted.VM.New.Keys):
		return "the VM " + wanted.Name + " got its user and its keys at its first start. Change them inside the VM too"
	case old.VM.New.Definition() != wanted.VM.New.Definition() && wanted.Desired == model.DesiredRunning:
		return "the VM " + wanted.Name + " restarts to get its new settings"
	}
	return ""
}
