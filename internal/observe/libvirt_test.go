package observe

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/digitalocean/go-libvirt"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/model"
)

const domainXML = `<domain type='kvm' id='3'>
  <name>lab_default</name>
  <description>Source: /home/user/lab/Vagrantfile</description>
  <memory unit='KiB'>2097152</memory>
  <devices>
    <disk type='file' device='disk'><source file='/images/lab.img' index='1'/><target dev='vda' bus='virtio'/></disk>
    <disk type='volume' device='disk'><source pool='fast' volume='data'/><target dev='vdb'/></disk>
    <disk type='network' device='disk'><auth username='u'><secret type='ceph' uuid='hidden-1'/></auth><source protocol='rbd' name='hidden-2'/><target dev='vdc'/></disk>
    <disk type='file' device='cdrom'><target dev='hda'/></disk>
    <interface type='network'><source network='private'/><target dev='vnet0'/></interface>
    <interface type='bridge'><source bridge='br0'/></interface>
    <interface type='user'/>
    <graphics type='vnc' port='5900' passwd='hidden-3'/>
  </devices>
  <commandline xmlns='http://libvirt.org/schemas/domain/qemu/1.0'><arg value='hidden-4'/></commandline>
</domain>`

// fakeDaemon answers like libvirt. The second domain disappears during the scan.
type fakeDaemon struct{ id uuid.UUID }

func (f fakeDaemon) ConnectListAllDomains(int32, libvirt.ConnectListAllDomainsFlags) ([]libvirt.Domain, uint32, error) {
	return []libvirt.Domain{{Name: "lab_default", UUID: libvirt.UUID(f.id)}, {Name: "gone"}}, 2, nil
}

func (f fakeDaemon) DomainLookupByUUID(id libvirt.UUID) (libvirt.Domain, error) {
	return libvirt.Domain{Name: "lab_default", UUID: id}, nil
}

func (f fakeDaemon) DomainGetXMLDesc(_ libvirt.Domain, flags libvirt.DomainXMLFlags) (string, error) {
	if flags&libvirt.DomainXMLSecure != 0 {
		return "", errors.New("the reader asked for passwords")
	}
	return domainXML, nil
}

func (f fakeDaemon) DomainGetState(domain libvirt.Domain, _ uint32) (int32, int32, error) {
	if domain.Name == "gone" {
		return 0, 0, libvirt.Error{Code: uint32(libvirt.ErrNoDomain)}
	}
	return int32(libvirt.DomainRunning), 0, nil
}

func (f fakeDaemon) DomainGetAutostart(libvirt.Domain) (int32, error) { return 1, nil }

func (f fakeDaemon) ConnectGetAllDomainStats([]libvirt.Domain, uint32, uint32) ([]libvirt.DomainStatsRecord, error) {
	var record libvirt.DomainStatsRecord
	for field, value := range map[string]any{
		"cpu.time": uint64(2_500_000_000), "balloon.rss": uint64(1024), "balloon.current": uint64(9), "block.count": uint32(2), "block.0.name": "vda",
		"block.0.rd.bytes": uint64(10), "block.1.rd.bytes": uint64(5), "block.0.rd.reqs": uint64(99), "block.0.wr.bytes": uint64(7), "net.count": uint32(0),
	} {
		record.Params = append(record.Params, libvirt.TypedParam{Field: field, Value: libvirt.TypedParamValue{I: value}})
	}
	return []libvirt.DomainStatsRecord{record}, nil
}

func TestDomainHasNoSecret(t *testing.T) {
	domains, err := listDomains(fakeDaemon{uuid.New()})
	if err != nil || len(domains) != 1 {
		t.Fatalf("got %+v, %v", domains, err)
	}
	got := domains[0].describe().Discovered
	want := model.Discovered{
		Key: model.DiscoveryKey("libvirt", "lab_default"), Kind: model.DiscoveredVM, Runtime: "libvirt", Name: "lab_default", State: model.ObservedRunning, RawState: "running",
		VagrantDirectory: "/home/user/lab", Mounts: []string{"/images/lab.img:vda", "fast/data:vdb", "no local file:vdc", "no local file:hda"},
		Networks: []string{"private", "br0"}, RestartPolicy: "autostart", MemoryLimitBytes: 2 << 30,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if text := fmt.Sprintf("%+v", domains); strings.Contains(text, "hidden-") {
		t.Errorf("a secret left the reader: %s", text)
	}
}

func TestDomainCounters(t *testing.T) {
	got, err := readCounters(fakeDaemon{}, uuid.NewString())
	want := DomainCounters{CPUSeconds: 2.5, MemoryBytes: 1 << 20, ReadBytes: 15, WrittenBytes: 7, ReceivedBytes: -1, TransmittedBytes: -1}
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}
