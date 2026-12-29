package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// base returns the image that the disks of all VMs with this image share. It downloads a missing one. The caller has the
// turn for bases.
func (e *Engine) base(ctx context.Context, wanted model.NewVM) (base store.Base, err error) {
	sum := sha256.Sum256([]byte(wanted.Image + "\n" + wanted.SHA256))
	name := "base-" + hex.EncodeToString(sum[:8]) + ".qcow2"
	if err := e.deleteUnusedBases(ctx, name); err != nil {
		return base, err
	}
	bases, err := e.store.Bases(ctx)
	if err != nil {
		return base, err
	}
	index := slices.IndexFunc(bases, func(base store.Base) bool { return base.Name == name })
	exists, err := e.vms.HasDisk(ctx, name)
	switch {
	case err != nil:
		return base, err
	case exists && index < 0:
		return base, fmt.Errorf("%w: libvirt has a disk %s already, and Firekeeper did not create it", runtime.ErrRefused, name)
	case exists && bases[index].SHA256 != "":
		return bases[index], nil
	case exists:
		if err := e.vms.DeleteDisk(ctx, name); err != nil {
			return base, err
		}
	case index >= 0:
		// Another download can have other content, which would destroy the disks that need the old one.
		if needed, err := e.isNeeded(ctx, bases[index]); err != nil {
			return base, err
		} else if needed {
			return base, fmt.Errorf("%w: the image %s is gone, and other disks need it. Put it back, or delete these disks", runtime.ErrRefused, name)
		}
	}
	// The row must be saved before the download, so a part of an image never counts as an image.
	if err := e.store.SaveBase(ctx, name, ""); err != nil {
		return base, err
	}
	digest, err := e.vms.CreateBase(ctx, runtime.BaseRequest{Name: name, Image: wanted.Image, SHA256: wanted.SHA256})
	if err != nil {
		return base, err
	}
	return store.Base{Name: name, SHA256: digest}, e.store.SaveBase(ctx, name, digest)
}

// cleanBases runs once at the start, because a user can delete a disk at any time.
func (e *Engine) cleanBases(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, changeTimeout)
	defer cancel()
	e.baseTurn <- struct{}{}
	defer func() { <-e.baseTurn }()
	if err := e.deleteUnusedBases(ctx, ""); err != nil && ctx.Err() == nil {
		e.log.Warn("cannot delete the images of VMs that nobody needs", "error", err)
	}
}

// deleteUnusedBases deletes the images that no disk needs, except one. The disk of a removed VM still needs its image.
func (e *Engine) deleteUnusedBases(ctx context.Context, except string) error {
	bases, err := e.store.Bases(ctx)
	if err != nil {
		return err
	}
	for _, base := range bases {
		if base.Name == except {
			continue
		}
		if needed, err := e.isNeeded(ctx, base); err != nil {
			return err
		} else if needed {
			continue
		}
		if err := e.vms.DeleteDisk(ctx, base.Name); err != nil {
			return err
		}
		if err := e.store.ForgetBase(ctx, base.Name); err != nil {
			return err
		}
	}
	return nil
}

// isNeeded asks both libvirt and the database, because the loss of an image destroys each disk that needs it.
func (e *Engine) isNeeded(ctx context.Context, base store.Base) (bool, error) {
	used, err := e.vms.UsedBases(ctx)
	if err != nil || slices.Contains(used, base.Name) {
		return true, err
	}
	for _, disk := range base.Disks {
		if exists, err := e.vms.HasDisk(ctx, disk); err != nil || exists {
			return true, err
		}
	}
	return false, nil
}
