package controller

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/metrics"
)

const (
	usagePeriod  = 7 * 24 * time.Hour
	unusedPeriod = 14 * 24 * time.Hour
	usageAge     = time.Hour // the hourly averages have no newer content
)

// hourOfUse is what a workload used in one hour. A field is negative without a value.
type hourOfUse struct {
	start            time.Time
	usedBytes        float64
	peakBytes        float64
	kills            float64
	throttledPercent float64
	cpuPercent       float64
}

type freeSpace struct {
	at          time.Time
	free, total float64
}

// nodeUsage is what the suggestions need to know about a node.
type nodeUsage struct {
	directories map[string][]freeSpace
	hours       []time.Time
	workloads   map[string][]hourOfUse      // by workload ID
	disks       map[string][]freeSpace      // by directory
	idle        map[string]metricstore.Idle // by workload ID, for unusedPeriod
}

// usageCache keeps a page that refreshes from reading a week of metrics each time.
type usageCache struct {
	mutex  sync.Mutex
	readAt map[string]time.Time
	nodes  map[string]nodeUsage
}

func (c *Controller) usageOf(ctx context.Context, nodeID string, now time.Time) (nodeUsage, error) {
	c.usage.mutex.Lock()
	defer c.usage.mutex.Unlock()
	if now.Sub(c.usage.readAt[nodeID]) < usageAge {
		return c.usage.nodes[nodeID], nil
	}
	usage := nodeUsage{workloads: map[string][]hourOfUse{}, disks: map[string][]freeSpace{}}
	err := c.metrics.Hours(ctx, nodeID, now.Add(-usagePeriod), usage.add)
	if err != nil {
		return usage, err
	}
	if usage.idle, err = c.metrics.Idle(ctx, nodeID, now.Add(-unusedPeriod)); err != nil {
		return usage, err
	}
	if c.usage.nodes == nil {
		c.usage.nodes, c.usage.readAt = map[string]nodeUsage{}, map[string]time.Time{}
	}
	c.usage.nodes[nodeID], c.usage.readAt[nodeID] = usage, now
	return usage, nil
}

func (u *nodeUsage) add(start time.Time, frame metrics.Frame) {
	for target, set := range frame {
		if target == metrics.Directories {
			if u.directories == nil {
				u.directories = map[string][]freeSpace{}
			}
			for key := range set {
				if size := known(set, key); size >= 0 {
					u.directories[key] = append(u.directories[key], freeSpace{at: start, free: -size})
				}
			}
			continue
		}
		if target != metrics.Node {
			u.workloads[target] = append(u.workloads[target], hourOfUse{start, known(set, "memory.used"), known(set, "memory.peak"), known(set, "memory.kills"), known(set, "cpu.throttled"), known(set, "cpu.use")})
			continue
		}
		if known(set, "memory.used") >= 0 || known(set, "cpu.user") >= 0 {
			u.hours = append(u.hours, start)
		}
		for name := range set {
			directory, isDisk := strings.CutPrefix(name, "disk.free:")
			if free, total := known(set, name), known(set, "disk.total:"+directory); isDisk && free >= 0 && total > 0 {
				u.disks[directory] = append(u.disks[directory], freeSpace{start, free, total})
			}
		}
	}
}

func known(set metrics.Set, name string) float64 {
	if reading, found := set[name]; found && reading.Gap == metrics.GapNone {
		return reading.Value
	}
	return -1
}
