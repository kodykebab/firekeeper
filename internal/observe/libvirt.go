package observe

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/digitalocean/go-libvirt"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Libvirt reads one libvirt daemon through its read-only socket. The daemon itself refuses a
// change on this socket.
type Libvirt struct{ socket string }

// domainReader hides the methods of the client that change a domain.
type domainReader interface {
	ConnectListAllDomains(results int32, flags libvirt.ConnectListAllDomainsFlags) ([]libvirt.Domain, uint32, error)
	DomainLookupByUUID(libvirt.UUID) (libvirt.Domain, error)
	DomainGetXMLDesc(libvirt.Domain, libvirt.DomainXMLFlags) (string, error)
	DomainGetState(domain libvirt.Domain, flags uint32) (state, reason int32, err error)
	DomainGetAutostart(libvirt.Domain) (int32, error)
	ConnectGetAllDomainStats(domains []libvirt.Domain, statistics, flags uint32) ([]libvirt.DomainStatsRecord, error)
}

// NewLibvirt returns a reader for the daemon with this socket, such as /run/libvirt/libvirt-sock.
func NewLibvirt(socket string) *Libvirt { return &Libvirt{socket + "-ro"} }

// List implements Domains.
func (l *Libvirt) List(ctx context.Context) ([]Domain, error) {
	client, disconnect, err := l.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	return listDomains(client)
}

// Counters implements Domains.
func (l *Libvirt) Counters(ctx context.Context, id string) (DomainCounters, error) {
	client, disconnect, err := l.connect(ctx)
	if err != nil {
		return DomainCounters{}, err
	}
	defer disconnect()
	return readCounters(client, id)
}

type openConnection struct{ net.Conn }

// Dial lets the library use an open connection.
func (c openConnection) Dial() (net.Conn, error) { return c.Conn, nil }

// connect ties the connection to the context, because the library has no timeouts.
func (l *Libvirt) connect(ctx context.Context) (client domainReader, disconnect func(), err error) {
	socket, err := new(net.Dialer).DialContext(ctx, "unix", l.socket)
	if err != nil {
		return nil, nil, err
	}
	release := context.AfterFunc(ctx, func() { socket.Close() })
	full := libvirt.NewWithDialer(openConnection{socket})
	if err := full.ConnectToURI(libvirt.QEMUSystem); err != nil {
		release()
		socket.Close()
		return nil, nil, err
	}
	return full, func() {
		release()
		socket.Close()
		<-full.Disconnected()
	}, nil
}

func listDomains(client domainReader) ([]Domain, error) {
	all, _, err := client.ConnectListAllDomains(1, 0)
	if err != nil {
		return nil, err
	}
	var result []Domain
	for _, domain := range all {
		described, err := readDomain(client, domain)
		if libvirt.IsNotFound(err) {
			continue // somebody removed it during the scan
		}
		if err != nil {
			return nil, fmt.Errorf("domain %s: %w", domain.Name, err)
		}
		result = append(result, described)
	}
	return result, nil
}

// domainDefinition is the part of the XML that leaves this file. The rest can hold passwords.
type domainDefinition struct {
	Description string `xml:"description"`
	MemoryKiB   int64  `xml:"memory"` // libvirt always answers in KiB
	Disks       []struct {
		Source struct {
			File   string `xml:"file,attr"`
			Device string `xml:"dev,attr"`
			Pool   string `xml:"pool,attr"`
			Volume string `xml:"volume,attr"`
		} `xml:"source"`
		Target struct {
			Device string `xml:"dev,attr"`
		} `xml:"target"`
	} `xml:"devices>disk"`
	Interfaces []struct {
		Source struct {
			Network string `xml:"network,attr"`
			Bridge  string `xml:"bridge,attr"`
			Device  string `xml:"dev,attr"`
		} `xml:"source"`
	} `xml:"devices>interface"`
}

func readDomain(client domainReader, domain libvirt.Domain) (Domain, error) {
	state, _, err := client.DomainGetState(domain, 0)
	if err != nil {
		return Domain{}, err
	}
	autostart, err := client.DomainGetAutostart(domain)
	if err != nil {
		return Domain{}, err
	}
	text, err := client.DomainGetXMLDesc(domain, 0)
	if err != nil {
		return Domain{}, err
	}
	var defined domainDefinition
	if err := xml.Unmarshal([]byte(text), &defined); err != nil {
		// The error of the parser can quote the text.
		return Domain{}, errors.New("the definition is not valid XML")
	}
	result := Domain{
		UUID: uuid.UUID(domain.UUID).String(), Name: domain.Name, Description: defined.Description,
		MemoryBytes: defined.MemoryKiB << 10, Autostart: autostart != 0,
	}
	result.State, result.RawState = domainState(libvirt.DomainState(state))
	for _, disk := range defined.Disks {
		source := first(disk.Source.File, disk.Source.Device, "no local file")
		if disk.Source.Volume != "" {
			source = disk.Source.Pool + "/" + disk.Source.Volume
		}
		result.Disks = append(result.Disks, source+":"+disk.Target.Device)
	}
	for _, network := range defined.Interfaces {
		if name := first(network.Source.Network, network.Source.Bridge, network.Source.Device); name != "" {
			result.Networks = append(result.Networks, name)
		}
	}
	return result, nil
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func domainState(state libvirt.DomainState) (model.ObservedState, string) {
	switch state {
	case libvirt.DomainRunning:
		return model.ObservedRunning, "running"
	case libvirt.DomainShutoff:
		return model.ObservedStopped, "shut off"
	case libvirt.DomainShutdown:
		return model.ObservedStopping, "shutting down"
	case libvirt.DomainCrashed:
		return model.ObservedCrashed, "crashed"
	case libvirt.DomainPaused:
		return model.ObservedPaused, "paused"
	case libvirt.DomainBlocked:
		return model.ObservedPaused, "blocked"
	case libvirt.DomainPmsuspended:
		return model.ObservedPaused, "suspended by the guest"
	}
	return model.ObservedOther, "no state"
}

const domainStatistics = uint32(libvirt.DomainStatsCPUTotal | libvirt.DomainStatsBalloon | libvirt.DomainStatsInterface | libvirt.DomainStatsBlock)

func readCounters(client domainReader, id string) (DomainCounters, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return DomainCounters{}, err
	}
	domain, err := client.DomainLookupByUUID(libvirt.UUID(parsed))
	if err != nil {
		return DomainCounters{}, err
	}
	records, err := client.ConnectGetAllDomainStats([]libvirt.Domain{domain}, domainStatistics, 0)
	if err != nil {
		return DomainCounters{}, err
	}
	if len(records) != 1 {
		return DomainCounters{}, errors.New("libvirt has no statistics of the domain")
	}
	result := DomainCounters{CPUSeconds: -1, MemoryBytes: -1, ReadBytes: -1, WrittenBytes: -1, ReceivedBytes: -1, TransmittedBytes: -1}
	add := func(sum *float64, value uint64) { *sum = max(*sum, 0) + float64(value) }
	for _, parameter := range records[0].Params {
		value, isCounter := parameter.Value.I.(uint64)
		if !isCounter {
			continue
		}
		// Each disk and each interface has a number, such as block.0.rd.bytes.
		group, rest, _ := strings.Cut(parameter.Field, ".")
		_, name, _ := strings.Cut(rest, ".")
		switch group + "." + name {
		case "block.rd.bytes":
			add(&result.ReadBytes, value)
		case "block.wr.bytes":
			add(&result.WrittenBytes, value)
		case "net.rx.bytes":
			add(&result.ReceivedBytes, value)
		case "net.tx.bytes":
			add(&result.TransmittedBytes, value)
		}
		switch parameter.Field {
		case "cpu.time":
			result.CPUSeconds = float64(value) / 1e9
		case "balloon.rss":
			result.MemoryBytes = float64(value) * 1024
		}
	}
	return result, nil
}
