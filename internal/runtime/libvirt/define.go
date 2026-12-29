package libvirt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/digitalocean/go-libvirt"

	"github.com/kodykebab/firekeeper/internal/libvirtsocket"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// metadataSpace marks the VMs that Firekeeper defined.
const metadataSpace = "https://github.com/kodykebab/firekeeper"

// createdDomain is the definition of a new VM. libvirt fills in the rest.
type createdDomain struct {
	XMLName xml.Name `xml:"domain"`
	Kind    string   `xml:"type,attr"`
	Name    string   `xml:"name"`
	UUID    string   `xml:"uuid"`
	Marks   struct {
		VM mark
	} `xml:"metadata"`
	Memory   sizeInBytes `xml:"memory"`
	CPUs     int         `xml:"vcpu"`
	System   systemKind  `xml:"os>type"`
	Features struct {
		ACPI struct{} `xml:"acpi"`
		APIC struct{} `xml:"apic"`
	} `xml:"features"`
	CPU        mode          `xml:"cpu"`
	OnPowerOff string        `xml:"on_poweroff"`
	OnReboot   string        `xml:"on_reboot"`
	OnCrash    string        `xml:"on_crash"`
	Disks      []createdDisk `xml:"devices>disk"`
	Card       struct {
		Kind    string `xml:"type,attr"`
		Address struct {
			Value string `xml:"address,attr"`
		} `xml:"mac"`
		Source struct {
			Network string `xml:"network,attr"`
		} `xml:"source"`
		Model kind `xml:"model"`
	} `xml:"devices>interface"`
	Console kind `xml:"devices>console"`
	// Video has no screen. Without it, the boot loader of some cloud images starts again and again.
	Video  kind `xml:"devices>video>model"`
	Random struct {
		Model   string `xml:"model,attr"`
		Backend struct {
			Model string `xml:"model,attr"`
			Path  string `xml:",chardata"`
		} `xml:"backend"`
	} `xml:"devices>rng"`
}

type mark struct {
	XMLName    xml.Name `xml:"https://github.com/kodykebab/firekeeper vm"`
	Definition string   `xml:"definition,attr"`
}

type sizeInBytes struct {
	Unit  string `xml:"unit,attr"`
	Value int64  `xml:",chardata"`
}

type systemKind struct {
	Machine string `xml:"machine,attr"`
	Value   string `xml:",chardata"`
}

type (
	kind struct {
		Value string `xml:"type,attr"`
	}
	mode struct {
		Value string `xml:"mode,attr"`
	}
)

type createdDisk struct {
	Kind   string `xml:"type,attr"`
	Device string `xml:"device,attr"`
	Driver struct {
		Name    string `xml:"name,attr"`
		Format  string `xml:"type,attr"`
		Discard string `xml:"discard,attr,omitempty"`
	} `xml:"driver"`
	Source fileSource `xml:"source"`
	// Base names every other file of the disk, so QEMU never opens one that only the content of the disk names.
	Base   backingStore `xml:"backingStore"`
	Target struct {
		Name string `xml:"dev,attr"`
		Bus  string `xml:"bus,attr"`
	} `xml:"target"`
	ReadOnly *struct{} `xml:"readonly"`
}

// backingStore is empty at the end of a chain.
type backingStore struct {
	Kind   string        `xml:"type,attr,omitempty"`
	Format *kind         `xml:"format"`
	Source *fileSource   `xml:"source"`
	Base   *backingStore `xml:"backingStore"`
}

type fileSource struct {
	File string `xml:"file,attr"`
}

// Define implements runtime.VMs.
func (d *Driver) Define(ctx context.Context, request runtime.VMRequest) error {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return err
	}
	defer disconnect()
	if err := checkNetwork(client, request.Intent.VM.New.Network); err != nil {
		return err
	}
	pool, err := openPool(client)
	if err != nil {
		return err
	}
	disk, err := client.StorageVolLookupByName(pool, request.Disk)
	if isMissing(err) {
		return fmt.Errorf("%w: the disk %s is gone from the storage pool %s", runtime.ErrRefused, request.Disk, poolName)
	}
	if err != nil {
		return err
	}
	if err := grow(client, disk, request.Intent.VM.New.DiskBytes); err != nil {
		return err
	}
	seedPath, err := saveSeed(client, pool, request)
	if err != nil {
		return err
	}
	diskPath, err := client.StorageVolGetPath(disk)
	if err != nil {
		return err
	}
	basePath := ""
	if request.Base != "" {
		if _, basePath, err = findBase(client, pool, request.Base); err != nil {
			return err
		}
	}
	text, err := xml.Marshal(definitionOf(request, diskPath, basePath, seedPath))
	if err != nil {
		return err
	}
	domain, err := client.DomainDefineXML(string(text))
	if err != nil {
		return err
	}
	// Without the mark, the agent would define the domain again and again.
	saved, err := markOf(client, domain)
	if err == nil && saved != request.Intent.VM.New.Definition() {
		err = errors.New("libvirt did not save the mark of Firekeeper in the domain")
	}
	return err
}

func definitionOf(request runtime.VMRequest, disk, base, seed string) createdDomain {
	intent := request.Intent
	domain := createdDomain{
		Kind: "kvm", Name: domainName(intent), UUID: intent.Domain(), CPUs: intent.VM.New.CPUs,
		Memory: sizeInBytes{"b", intent.VM.New.MemoryBytes}, System: systemKind{"q35", "hvm"}, CPU: mode{"host-passthrough"},
		OnPowerOff: "destroy", OnReboot: "restart", OnCrash: "destroy", Console: kind{"pty"}, Video: kind{"vga"},
		Disks: []createdDisk{newDisk("disk", "qcow2", disk, "vda", "virtio"), newDisk("cdrom", "raw", seed, "sda", "sata")},
	}
	if base != "" {
		domain.Disks[0].Base = backingStore{Kind: "file", Format: &kind{"qcow2"}, Source: &fileSource{base}, Base: &backingStore{}}
	}
	domain.Marks.VM.Definition = intent.VM.New.Definition()
	domain.Disks[0].Driver.Discard, domain.Disks[1].ReadOnly = "unmap", &struct{}{}
	domain.Card.Kind, domain.Card.Source.Network, domain.Card.Model.Value = "network", intent.VM.New.Network, "virtio"
	domain.Card.Address.Value = cardAddress(intent.WorkloadID)
	domain.Random.Model, domain.Random.Backend.Model, domain.Random.Backend.Path = "virtio", "random", "/dev/urandom"
	return domain
}

func newDisk(device, format, path, name, bus string) createdDisk {
	disk := createdDisk{Kind: "file", Device: device}
	disk.Driver.Name, disk.Driver.Format, disk.Source.File = "qemu", format, path
	disk.Target.Name, disk.Target.Bus = name, bus
	return disk
}

// cardAddress stays the same for each new definition, so the VM keeps its IP address.
func cardAddress(workloadID string) string {
	sum := sha256.Sum256([]byte(workloadID))
	return net.HardwareAddr{0x52, 0x54, 0x00, sum[0], sum[1], sum[2]}.String()
}

func checkNetwork(client *libvirt.Libvirt, name string) error {
	network, err := client.NetworkLookupByName(name)
	if isMissing(err) {
		return fmt.Errorf("%w: libvirt has no network %s", runtime.ErrRefused, name)
	}
	if err != nil {
		return err
	}
	active, err := client.NetworkIsActive(network)
	if err == nil && active == 0 {
		return fmt.Errorf("%w: the libvirt network %s is off. Run `sudo virsh net-autostart %s && sudo virsh net-start %s` on the node", runtime.ErrRefused, name, name, name)
	}
	return err
}

func saveSeed(client *libvirt.Libvirt, pool libvirt.StoragePool, request runtime.VMRequest) (path string, err error) {
	content, err := seed(request)
	if err != nil {
		return "", err
	}
	name := seedName(domainName(request.Intent))
	if err := deleteVolume(client, pool, name); err != nil {
		return "", err
	}
	volume, err := client.StorageVolCreateXML(pool, volumeXML(name, "raw", int64(len(content)), "", ""), 0)
	if err != nil {
		return "", err
	}
	if err := client.StorageVolUpload(volume, bytes.NewReader(content), 0, uint64(len(content)), 0); err != nil {
		return "", err
	}
	return client.StorageVolGetPath(volume)
}

// Undefine implements runtime.VMs.
func (d *Driver) Undefine(ctx context.Context, id string) error {
	return d.change(ctx, id, func(client *libvirt.Libvirt, domain libvirt.Domain) error {
		mark, err := markOf(client, domain)
		if err != nil {
			return err
		}
		if mark == "" {
			return fmt.Errorf("%w: another tool defined this VM", runtime.ErrRefused)
		}
		pool, err := openPool(client)
		if err != nil {
			return err
		}
		if err := deleteVolume(client, pool, seedName(domain.Name)); err != nil {
			return err
		}
		return client.DomainUndefineFlags(domain, libvirt.DomainUndefineManagedSave|libvirt.DomainUndefineSnapshotsMetadata|libvirt.DomainUndefineNvram|libvirt.DomainUndefineCheckpointsMetadata)
	})
}

func domainName(intent model.Intent) string { return "fk-" + intent.Stack + "." + intent.Name }

func seedName(domainName string) string { return strings.TrimPrefix(domainName, "fk-") + ".seed.iso" }

// markOf returns the definition that Firekeeper gave to the domain, or "" for the domain of another tool.
func markOf(client *libvirt.Libvirt, domain libvirt.Domain) (string, error) {
	text, err := client.DomainGetMetadata(domain, int32(libvirt.DomainMetadataElement), libvirt.OptString{metadataSpace}, libvirt.DomainAffectConfig)
	// The second code is the answer for a domain that is not persistent.
	if hasCode(err, libvirt.ErrNoDomainMetadata) || hasCode(err, libvirt.ErrOperationInvalid) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// libvirt removes the name space from its answer.
	var saved struct {
		Definition string `xml:"definition,attr"`
	}
	if err := xml.Unmarshal([]byte(text), &saved); err != nil {
		return "", fmt.Errorf("read the metadata of the domain: %w", err)
	}
	return saved.Definition, nil
}

func isMissing(err error) bool {
	return hasCode(err, libvirt.ErrNoStoragePool) || hasCode(err, libvirt.ErrNoStorageVol) || hasCode(err, libvirt.ErrNoNetwork)
}

func hasCode(err error, code libvirt.ErrorNumber) bool {
	var answer libvirt.Error
	return errors.As(err, &answer) && libvirt.ErrorNumber(answer.Code) == code
}
