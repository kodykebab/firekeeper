package controller

import (
	"context"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	minimumReserveBytes = 1 << 30
	peakTime            = 7 * 24 * time.Hour
)

// checkMemory compares the limits of everything on the node with its memory.
func (c *Controller) checkMemory(ctx context.Context, tx *store.Tx, p *stackPlan) error {
	total := p.node.Information.MemoryBytes
	if total == 0 {
		p.warnings = append(p.warnings, "the memory of the node is not known yet, so nothing checked the limits")
		return nil
	}
	saved, err := tx.NodeWorkloads(p.node.ID)
	if err != nil {
		return err
	}
	vms := map[string]int64{}
	for _, workload := range saved {
		vms[workload.Intent.WorkloadID] = workload.Status.Instance.MemoryBytes
	}
	var containers, domains int64
	for _, intent := range p.together(saved) {
		if !intent.IsVM() {
			containers += intent.Container.MemoryBytes
			continue
		}
		if vms[intent.WorkloadID] == 0 {
			p.warnings = append(p.warnings, "the memory of the VM "+intent.Stack+"/"+intent.Name+" is not known yet, so the check left it out")
		}
		domains += vms[intent.WorkloadID]
	}
	observed, err := c.observedMemory(ctx, tx, p.node.ID)
	if err != nil {
		return err
	}
	reserve := max(minimumReserveBytes, total/10)
	if containers+domains+observed+reserve > total {
		return invalid("the node %s has %d MiB of memory. Its containers need %d MiB, its VMs %d MiB and its observed workloads %d MiB, and %d MiB stay reserved for the host",
			p.node.Name, total>>20, containers>>20, domains>>20, observed>>20, reserve>>20)
	}
	return nil
}

// observedMemory adds the limits of the observed workloads. One without a limit counts with its
// recorded peak.
func (c *Controller) observedMemory(ctx context.Context, tx *store.Tx, nodeID string) (total int64, err error) {
	known, err := tx.Observed(nodeID)
	if err != nil {
		return 0, err
	}
	var unlimited []string
	for _, observed := range known {
		switch {
		case observed.Workload.State == model.ObservedMissing:
		case observed.Workload.MemoryLimitBytes > 0:
			total += observed.Workload.MemoryLimitBytes
		default:
			unlimited = append(unlimited, observed.Workload.Key)
		}
	}
	peaks, now := map[string]int64{}, time.Now()
	for step, length := range map[time.Duration]time.Duration{metricstore.Hour: peakTime, metricstore.TenSeconds: time.Hour} {
		// A small group keeps the answer below the limit of points.
		for start := 0; start < len(unlimited); start += 50 {
			series, err := c.metrics.Query(ctx, metricstore.Request{
				NodeID: nodeID, Targets: unlimited[start:min(start+50, len(unlimited))], Names: []string{"memory.peak"},
				From: now.Add(-length), To: now, Step: step,
			}, now)
			if err != nil {
				return 0, err
			}
			for _, one := range series {
				for _, point := range one.Points {
					if point.Gap == metrics.GapNone {
						peaks[one.Target] = max(peaks[one.Target], int64(point.Value))
					}
				}
			}
		}
	}
	for _, peak := range peaks {
		total += peak
	}
	return total, nil
}
