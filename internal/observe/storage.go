package observe

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

// Device describes one disk the kernel exposes to the host.
type Device struct {
	Name, Medium, State string
	CapacityBytes       int64
}

// Mount is a local filesystem. A zero capacity means statfs failed.
type Mount struct {
	Source, Directory, Filesystem, Device string
	TotalBytes, FreeBytes                 int64
	ReadOnly                              bool
}

func (h host) devices() (out []Device) {
	entries, _ := os.ReadDir(filepath.Join(h.root, "/sys/block"))
	for _, entry := range entries {
		base := "/sys/block/" + entry.Name() + "/"
		if _, err := os.Stat(filepath.Join(h.root, base, "device")); err != nil {
			continue
		}
		size, _ := h.number(base + "size")
		state, _ := h.read(base + "device/state")
		disk := Device{Name: entry.Name(), CapacityBytes: int64(size) * sectorBytes, State: strings.TrimSpace(state)}
		if rotational, ok := h.number(base + "queue/rotational"); ok {
			if rotational == 1 {
				disk.Medium = "rotational"
			} else if rotational == 0 {
				disk.Medium = "solid-state"
			}
		}
		out = append(out, disk)
		if len(out) == 64 {
			break
		}
	}
	return out
}

func (h host) mounts() (out []Mount) {
	content, _ := h.read("/proc/mounts")
	devices := map[string]bool{}
	for line := range strings.Lines(content) {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "/dev/") || strings.HasPrefix(fields[0], "/dev/loop") || !utf8.ValidString(line) || devices[fields[0]] {
			continue
		}
		devices[fields[0]] = true
		m := Mount{Source: fields[0], Directory: strings.ReplaceAll(fields[1], `\040`, " "), Filesystem: fields[2], ReadOnly: slices.Contains(strings.Split(fields[3], ","), "ro")}
		var status unix.Statfs_t
		if unix.Statfs(filepath.Join(h.root, m.Directory), &status) == nil {
			m.FreeBytes = int64(status.Bavail) * int64(status.Bsize)
			m.TotalBytes = int64(status.Blocks) * int64(status.Bsize)
		}
		out = append(out, m)
		if len(out) == maximumFilesystems {
			break
		}
	}
	return out
}

func (h host) storage(inventory *Inventory) {
	inventory.Devices, inventory.Mounts = h.devices(), h.mounts()
	for i, m := range inventory.Mounts {
		name := filepath.Base(m.Source)
		for _, disk := range inventory.Devices {
			if name != disk.Name {
				if !strings.HasPrefix(name, disk.Name) {
					continue
				}
				if _, err := os.Stat(filepath.Join(h.root, "sys/block", disk.Name, name, "partition")); err != nil {
					continue
				}
			}
			inventory.Mounts[i].Device = disk.Name
			break
		}
	}
}

func (h host) filesystems(set metrics.Set) {
	for _, m := range h.mounts() {
		if m.TotalBytes == 0 {
			set["disk.free:"+m.Directory] = metrics.Missing(metrics.GapReadFailed)
			continue
		}
		set["disk.free:"+m.Directory] = metrics.Value(float64(m.FreeBytes))
		set["disk.total:"+m.Directory] = metrics.Value(float64(m.TotalBytes))
	}
}
