package libvirt

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/digitalocean/go-libvirt"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	"github.com/kodykebab/firekeeper/internal/libvirtsocket"
	"github.com/kodykebab/firekeeper/internal/model"
)

// definition is the part of the domain XML that the checks need.
type definition struct {
	OnPowerOff string `xml:"on_poweroff"`
	OnCrash    string `xml:"on_crash"`
	Disks      []disk `xml:"devices>disk"`
}

type disk struct {
	Kind   string `xml:"type,attr"`
	Source *struct {
		File string `xml:"file,attr"`
	} `xml:"source"`
	Target struct {
		Device string `xml:"dev,attr"`
	} `xml:"target"`
}

// Problem implements runtime.VMs.
func (d *Driver) Problem(ctx context.Context, id string, volumes []model.Volume) (string, error) {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return "", err
	}
	defer disconnect()
	domain, err := lookup(client, id)
	if err != nil {
		return "", err
	}
	if problem, err := startProblem(client, domain); problem != "" || err != nil {
		return problem, err
	}
	text, err := client.DomainGetXMLDesc(domain, libvirt.DomainXMLInactive)
	if err != nil {
		return "", err
	}
	var defined definition
	if err := xml.Unmarshal([]byte(text), &defined); err != nil {
		return "", fmt.Errorf("read the definition of the domain: %w", err)
	}
	if problem := defined.restartProblem(); problem != "" {
		return problem, nil
	}
	mark, err := markOf(client, domain)
	if err != nil {
		return "", err
	}
	active, err := client.DomainIsActive(domain)
	if err != nil {
		return "", err
	}
	for _, disk := range defined.Disks {
		// For a running domain, libvirt asks QEMU, which does not answer during a shutdown.
		if active == 0 {
			if problem, err := disk.readProblem(client, domain); problem != "" || err != nil {
				return problem, err
			}
		}
		if problem := disk.volumeProblem(volumes); problem != "" && mark == "" {
			return problem, nil
		}
	}
	return "", nil
}

// startProblem checks that only Firekeeper starts the domain, and from its disks.
func startProblem(client *libvirt.Libvirt, domain libvirt.Domain) (string, error) {
	persistent, err := client.DomainIsPersistent(domain)
	if err != nil {
		return "", err
	}
	if persistent == 0 {
		return "the domain is not persistent, so libvirt forgets it when it stops", nil
	}
	saved, err := client.DomainHasManagedSaveImage(domain, 0)
	if err != nil {
		return "", err
	}
	if saved != 0 {
		return "the domain has a managed save image, so a start would restore old memory", nil
	}
	autostart, err := client.DomainGetAutostart(domain)
	if err != nil {
		return "", err
	}
	if autostart != 0 {
		return "autostart is on, so libvirt can also start the domain", nil
	}
	return "", nil
}

func (d definition) restartProblem() string {
	if strings.Contains(d.OnCrash, "restart") {
		return "on_crash is " + d.OnCrash + ", so libvirt can also start the domain"
	}
	if strings.Contains(d.OnPowerOff, "restart") {
		return "on_poweroff is " + d.OnPowerOff + ", so the domain cannot stop"
	}
	return ""
}

// readProblem lets libvirt open the disk with its own rights. The agent often has no right to read it.
func (d disk) readProblem(client *libvirt.Libvirt, domain libvirt.Domain) (string, error) {
	if d.Source == nil {
		return "", nil // an empty drive
	}
	_, _, _, err := client.DomainGetBlockInfo(domain, d.Target.Device, 0)
	if errors.As(err, new(libvirt.Error)) {
		return fmt.Sprintf("the disk %s is not readable: %s", d.Target.Device, err), nil
	}
	return "", err
}

// volumeProblem finds a disk that can be on a filesystem that is not mounted.
func (d disk) volumeProblem(volumes []model.Volume) string {
	if d.Source == nil || d.Kind != "file" {
		return ""
	}
	root, err := volume.OnRootFilesystem(d.Source.File)
	if err != nil {
		return fmt.Sprintf("the filesystem of the disk %s is not known: %s", d.Source.File, err)
	}
	if root {
		return ""
	}
	for _, declared := range volumes {
		if inside, err := filepath.Rel(declared.Directory, d.Source.File); err == nil && filepath.IsLocal(inside) {
			return ""
		}
	}
	return "the disk " + d.Source.File + " is not on the root filesystem, and no volume of the stack contains it"
}
