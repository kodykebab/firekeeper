package observe

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

const (
	sectorBytes = 512
	// The kernel reports CPU time to user space in this unit on every platform.
	ticksPerSecond     = 100
	maximumFilesystems = 16
)

// host reads /proc and /sys. Tests give it another root.
type host struct{ root string }

func (h host) read(path string) (string, error) {
	content, err := os.ReadFile(filepath.Join(h.root, path))
	return string(content), err
}

// number reads a file that holds one number.
func (h host) number(path string) (float64, bool) {
	content, err := h.read(path)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(content), 64)
	return value, err == nil
}

// table reads lines such as "MemTotal: 5 kB" or "usage_usec 5" as numbers by name.
func (h host) table(path string) (map[string]float64, bool) {
	content, err := h.read(path)
	if err != nil {
		return nil, false
	}
	values := map[string]float64{}
	for line := range strings.Lines(content) {
		if fields := strings.Fields(line); len(fields) >= 2 {
			if value, err := strconv.ParseFloat(fields[1], 64); err == nil {
				values[strings.TrimSuffix(fields[0], ":")] = value
			}
		}
	}
	return values, true
}

func parse(fields []string, index int) float64 {
	if index >= len(fields) {
		return 0
	}
	value, _ := strconv.ParseFloat(fields[index], 64)
	return value
}

// node returns the values and the counters of the host.
func (h host) node() (metrics.Set, counters) {
	set, count := metrics.Set{}, counters{}
	h.processor(set, count)
	h.memory(set)
	h.pressure(count, "/proc/pressure/", "")
	h.disks(count)
	h.filesystems(set)
	h.network(count)
	h.battery(set)
	return set, count
}

func (h host) processor(set metrics.Set, count counters) {
	content, err := h.read("/proc/stat")
	if err != nil {
		return
	}
	cores := 0
	for line := range strings.Lines(content) {
		fields := strings.Fields(line)
		if len(fields) < 8 || !strings.HasPrefix(fields[0], "cpu") {
			continue
		}
		user, system := parse(fields, 1)+parse(fields, 2), parse(fields, 3)+parse(fields, 6)+parse(fields, 7)
		if fields[0] == "cpu" {
			count["cpu.user"], count["cpu.system"], count["cpu.iowait"] = percent(user/ticksPerSecond), percent(system/ticksPerSecond), percent(parse(fields, 5)/ticksPerSecond)
			continue
		}
		cores++
		count["cpu.core:"+strings.TrimPrefix(fields[0], "cpu")] = percent((user + system) / ticksPerSecond)
	}
	for _, name := range []string{"cpu.user", "cpu.system", "cpu.iowait"} {
		// The total counts every core, so all cores together are 100 percent.
		count[name] /= float64(max(cores, 1))
	}
	if load, err := h.read("/proc/loadavg"); err == nil {
		set["cpu.load"] = metrics.Value(parse(strings.Fields(load), 0))
	}
}

func (h host) memory(set metrics.Set) {
	values, found := h.table("/proc/meminfo")
	if !found {
		return
	}
	kibibytes := func(name string) float64 { return values[name] * 1024 }
	set["memory.total"] = metrics.Value(kibibytes("MemTotal"))
	set["memory.available"] = metrics.Value(kibibytes("MemAvailable"))
	set["memory.used"] = metrics.Value(kibibytes("MemTotal") - kibibytes("MemAvailable"))
	set["memory.cache"] = metrics.Value(kibibytes("Cached") + kibibytes("Buffers"))
	set["swap.used"] = metrics.Missing(metrics.GapNotSupported)
	if values["SwapTotal"] > 0 {
		set["swap.used"] = metrics.Value(kibibytes("SwapTotal") - kibibytes("SwapFree"))
	}
	if content, err := h.read("/sys/block/zram0/mm_stat"); err == nil {
		if fields := strings.Fields(content); parse(fields, 1) > 0 {
			set["zram.ratio"] = metrics.Value(parse(fields, 0) / parse(fields, 1))
		}
	}
}

// pressure reads the share of time in which some task waited.
func (h host) pressure(count counters, directory, suffix string) {
	for _, resource := range []string{"cpu", "memory", "io"} {
		content, err := h.read(directory + resource + suffix)
		if err != nil {
			continue
		}
		first, _, _ := strings.Cut(content, "\n")
		if _, total, found := strings.Cut(first, "total="); found && strings.HasPrefix(first, "some") {
			microseconds, err := strconv.ParseFloat(strings.TrimSpace(total), 64)
			if err == nil {
				count["pressure."+resource] = percent(microseconds / 1e6)
			}
		}
	}
}

// disks adds up the physical disks. The layers above them would count the same bytes again.
func (h host) disks(count counters) {
	entries, err := os.ReadDir(filepath.Join(h.root, "/sys/block"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		directory := "/sys/block/" + entry.Name()
		if _, err := os.Stat(filepath.Join(h.root, directory, "device")); err != nil {
			continue
		}
		content, err := h.read(directory + "/stat")
		if err != nil {
			continue
		}
		fields := strings.Fields(content)
		count["disk.operations"] += parse(fields, 0) + parse(fields, 4)
		count["disk.read"] += parse(fields, 2) * sectorBytes
		count["disk.write"] += parse(fields, 6) * sectorBytes
		count["disk.busy:"+entry.Name()] = percent(parse(fields, 9) / 1000)
	}
}

func (h host) filesystems(set metrics.Set) {
	content, err := h.read("/proc/mounts")
	if err != nil {
		return
	}
	devices := map[string]bool{}
	for line := range strings.Lines(content) {
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.HasPrefix(fields[0], "/dev/") || strings.HasPrefix(fields[0], "/dev/loop") || devices[fields[0]] || len(devices) >= maximumFilesystems {
			continue
		}
		devices[fields[0]] = true
		// The kernel writes a space in a path as \040.
		path := strings.ReplaceAll(fields[1], `\040`, " ")
		var status unix.Statfs_t
		if err := unix.Statfs(filepath.Join(h.root, path), &status); err != nil {
			set["disk.free:"+path] = metrics.Missing(metrics.GapReadFailed)
			continue
		}
		set["disk.free:"+path] = metrics.Value(float64(status.Bavail) * float64(status.Bsize))
		set["disk.total:"+path] = metrics.Value(float64(status.Blocks) * float64(status.Bsize))
	}
}

// network adds up the physical interfaces. Bridges and tunnels would count the same bytes again.
func (h host) network(count counters) {
	content, err := h.read("/proc/net/dev")
	if err != nil {
		return
	}
	h.interfaces(count, content, func(name string) bool {
		_, err := os.Stat(filepath.Join(h.root, "/sys/class/net", name, "device"))
		return err == nil
	})
}

func (h host) interfaces(count counters, content string, include func(string) bool) {
	scanner := bufio.NewScanner(bytes.NewReader([]byte(content)))
	for scanner.Scan() {
		name, values, found := strings.Cut(scanner.Text(), ":")
		if name = strings.TrimSpace(name); !found || !include(name) {
			continue
		}
		fields := strings.Fields(values)
		count["network.receive"] += parse(fields, 0)
		count["network.transmit"] += parse(fields, 8)
	}
}

func (h host) battery(set metrics.Set) {
	entries, err := os.ReadDir(filepath.Join(h.root, "/sys/class/power_supply"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		directory := "/sys/class/power_supply/" + entry.Name() + "/"
		if kind, err := h.read(directory + "type"); err != nil || strings.TrimSpace(kind) != "Battery" {
			continue
		}
		if level, found := h.number(directory + "capacity"); found {
			set["battery.level:"+entry.Name()] = metrics.Value(level)
		}
		if power, found := h.number(directory + "power_now"); found {
			set["battery.power:"+entry.Name()] = metrics.Value(power / 1e6)
		}
	}
}
