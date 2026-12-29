package observe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

// Target is one workload to sample.
type Target struct {
	ID      string
	Running bool
	// ProcessID is the main process of a container. DomainUUID selects a VM instead.
	ProcessID   int
	DomainUUID  string
	ContainerID string // set for an existing container
	StartedAt   time.Time
	HostNetwork bool
	// Idles means that the workload may sleep when nobody uses it.
	Idles  bool
	Asleep bool
}

// domainsTimeout is for all VMs of a sample together. A libvirt that hangs must not stop the metrics of the others.
const domainsTimeout = 3 * time.Second

// cgroup returns the directory with the counters of the container.
func (h host) cgroup(processID int) (string, error) {
	content, err := h.read(fmt.Sprintf("/proc/%d/cgroup", processID))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(content) {
		if group, found := strings.CutPrefix(strings.TrimSpace(line), "0::"); found && group != "/" {
			return filepath.Join("/sys/fs/cgroup", group) + "/", nil
		}
	}
	return "", errors.New("the process has no control group of version 2")
}

// container reads every runtime from the same kernel files, so the values mean the same.
func (h host) container(target Target) (metrics.Set, counters, error) {
	directory, err := h.cgroup(target.ProcessID)
	if err != nil {
		return nil, nil, err
	}
	set, count := metrics.Set{}, counters{}
	if values, found := h.table(directory + "cpu.stat"); found {
		count["cpu.use"] = percent(values["usage_usec"] / 1e6)
		count["cpu.throttled"] = percent(values["throttled_usec"] / 1e6)
	}
	for name, file := range map[string]string{"memory.used": "memory.current", "memory.peak": "memory.peak", "processes": "pids.current"} {
		if value, found := h.number(directory + file); found {
			set[name] = metrics.Value(value)
		}
	}
	if values, found := h.table(directory + "memory.stat"); found {
		set["memory.cache"] = metrics.Value(values["file"])
	}
	if values, found := h.table(directory + "memory.events"); found {
		set["memory.kills"] = metrics.Value(values["oom_kill"])
	}
	h.pressure(count, directory, ".pressure")
	h.groupDisk(count, directory)
	if content, err := h.read(fmt.Sprintf("/proc/%d/net/dev", target.ProcessID)); err == nil && !target.HostNetwork {
		h.interfaces(count, content, func(name string) bool { return name != "lo" })
	}
	return set, count, nil
}

// groupDisk adds up the physical disks. The kernel also lists the layers above them.
func (h host) groupDisk(count counters, directory string) {
	content, err := h.read(directory + "io.stat")
	if err != nil {
		return
	}
	count["disk.read"], count["disk.write"] = 0, 0
	for line := range strings.Lines(content) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(h.root, "/sys/dev/block", fields[0], "device")); err != nil {
			continue
		}
		for _, field := range fields[1:] {
			name, text, _ := strings.Cut(field, "=")
			value, _ := strconv.ParseFloat(text, 64)
			switch name {
			case "rbytes":
				count["disk.read"] += value
			case "wbytes":
				count["disk.write"] += value
			}
		}
	}
}

func (c DomainCounters) values() (metrics.Set, counters) {
	set, count := metrics.Set{}, counters{}
	if c.MemoryBytes >= 0 {
		set["memory.used"] = metrics.Value(c.MemoryBytes)
	}
	for name, value := range map[string]float64{
		"cpu.use": c.CPUSeconds * 100, "disk.read": c.ReadBytes, "disk.write": c.WrittenBytes,
		"network.receive": c.ReceivedBytes, "network.transmit": c.TransmittedBytes,
	} {
		if value >= 0 {
			count[name] = value
		}
	}
	return set, count
}

// Metrics that every host and every workload reports, with a value or with a reason.
var (
	nodeMetrics = []string{
		"cpu.user", "cpu.system", "cpu.iowait", "cpu.load", "memory.total", "memory.used", "memory.available", "memory.cache", "swap.used",
		"pressure.cpu", "pressure.memory", "pressure.io", "disk.read", "disk.write", "disk.operations", "network.receive", "network.transmit",
	}
	workloadMetrics = []string{
		"cpu.use", "cpu.throttled", "memory.used", "memory.cache", "memory.peak", "memory.kills", "processes",
		"pressure.cpu", "pressure.memory", "pressure.io", "disk.read", "disk.write", "network.receive", "network.transmit",
	}
)

// complete gives a reason to each expected metric that is absent.
func complete(set metrics.Set, names []string, gap metrics.Gap) metrics.Set {
	for _, name := range names {
		if _, found := set[name]; !found {
			set[name] = metrics.Missing(gap)
		}
	}
	return set
}

// sampler turns counters into rates. One goroutine uses it.
type sampler struct {
	host      host
	domains   Domains // nil without libvirt
	gpus      gpus
	baselines map[string]baseline
}

// sample reads the host and all targets once.
func (s *sampler) sample(ctx context.Context, targets []Target) metrics.Frame {
	frame, next := metrics.Frame{}, map[string]baseline{}
	set, count := s.host.node()
	now := time.Now()
	next[metrics.Node] = s.baselines[metrics.Node].rates(set, now, "", count)
	s.gpus.read(ctx, s.host, set)
	frame[metrics.Node] = complete(set, nodeMetrics, metrics.GapNotSupported)
	domains, cancel := context.WithTimeout(ctx, domainsTimeout)
	defer cancel()
	for _, target := range targets {
		if !target.Running {
			frame[target.ID] = complete(metrics.Set{}, workloadMetrics, metrics.GapNotRunning)
			continue
		}
		set, count, err := s.workload(domains, target)
		if err != nil {
			frame[target.ID] = complete(metrics.Set{}, workloadMetrics, metrics.GapReadFailed)
			continue
		}
		identity := fmt.Sprint(target.ProcessID, target.DomainUUID, target.StartedAt.UnixNano())
		next[target.ID] = s.baselines[target.ID].rates(set, time.Now(), identity, count)
		frame[target.ID] = complete(set, workloadMetrics, metrics.GapNotSupported)
	}
	for _, target := range targets {
		if target.Idles {
			target.addSleep(frame[target.ID])
		}
	}
	s.baselines = next
	return frame
}

// addSleep counts the interval as asleep or awake. A workload that is down is neither.
func (t Target) addSleep(set metrics.Set) {
	asleep, awake := 0.0, 0.0
	if t.Asleep {
		asleep = metrics.Interval.Seconds()
	} else if t.Running {
		awake = metrics.Interval.Seconds()
	}
	set[metrics.Asleep], set[metrics.Awake] = metrics.Value(asleep), metrics.Value(awake)
}

func (s *sampler) workload(ctx context.Context, target Target) (metrics.Set, counters, error) {
	if target.DomainUUID == "" {
		return s.host.container(target)
	}
	if s.domains == nil {
		return nil, nil, errors.New("libvirt is not configured")
	}
	values, err := s.domains.Counters(ctx, target.DomainUUID)
	if err != nil {
		return nil, nil, err
	}
	set, count := values.values()
	return set, count, nil
}
