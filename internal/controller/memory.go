package controller

import (
	"context"
	"fmt"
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

// memoryNeed is the memory that everything on a node can use.
type memoryNeed struct {
	total, containers, domains, observed, reserve int64
	// unknown names the VMs and the existing containers without a known limit.
	unknown     []string
	missingPeak bool
}

func (n memoryNeed) freeBytes() int64 {
	return n.total - n.containers - n.domains - n.observed - n.reserve
}

// checkMemory compares the limits of everything on the node with its memory.
func (c *Controller) checkMemory(ctx context.Context, tx *store.Tx, p *stackPlan) error {
	if p.node.Information.MemoryBytes == 0 {
		p.warnings = append(p.warnings, "the memory of the node is not known yet, so nothing checked the limits")
		return nil
	}
	need, err := c.memoryNeed(ctx, tx, p)
	if err != nil {
		return err
	}
	if need.missingPeak {
		p.warnings = append(p.warnings, "an observed workload has no memory limit or recorded peak. Available memory is unknown and the check omits that workload")
	}
	for _, name := range need.unknown {
		p.warnings = append(p.warnings, "the memory limit of "+name+" is not known, so the check left it out")
	}
	if p.freeBytes = need.freeBytes(); p.freeBytes < 0 {
		return invalid("the node %s has %d MiB of memory. Its containers need %d MiB, its VMs %d MiB and its observed workloads %d MiB, and %d MiB stay reserved for the host",
			p.node.Name, need.total>>20, need.containers>>20, need.domains>>20, need.observed>>20, need.reserve>>20)
	}
	return nil
}

// memoryNeed adds the limits on the node after the plan.
func (c *Controller) memoryNeed(ctx context.Context, tx *store.Tx, p *stackPlan) (need memoryNeed, err error) {
	saved, err := tx.NodeWorkloads(p.node.ID)
	if err != nil {
		return need, err
	}
	limits, takenOver := map[string]int64{}, map[string]bool{}
	for _, workload := range saved {
		limits[workload.Intent.WorkloadID] = workload.Status.Instance.MemoryBytes
	}
	for _, intent := range p.together(saved) {
		limit, sum := limits[intent.WorkloadID], &need.containers
		switch {
		case intent.IsVM():
			sum = &need.domains
			if intent.CreatesVM() {
				limit = intent.VM.New.MemoryBytes
			}
		case intent.TakesOver():
			id := intent.Container.Existing.ID
			takenOver[id] = true
			if limit == 0 {
				limit = c.discoveries.memoryLimit(p.node.ID, id)
			}
		default:
			limit = intent.Container.MemoryBytes
		}
		if limit == 0 {
			need.unknown = append(need.unknown, intent.Stack+"/"+intent.Name)
		}
		*sum += limit
	}
	need.total = p.node.Information.MemoryBytes
	need.reserve = max(minimumReserveBytes, need.total/10)
	need.observed, need.missingPeak, err = c.observedMemory(ctx, tx, p.node.ID, takenOver)
	return need, err
}

// switchWarning tells when the old and the new version of an app do not fit on the node together.
func (c *Controller) switchWarning(ctx context.Context, tx *store.Tx, node store.Node, app model.Intent) (string, error) {
	oneAtATime := app.Exclusive() || app.Container.Image == "" || app.Desired != model.DesiredRunning
	if oneAtATime || node.Information.MemoryBytes == 0 {
		return "", nil
	}
	need, err := c.memoryNeed(ctx, tx, &stackPlan{node: node})
	free := max(0, need.freeBytes())
	if err != nil || app.Container.MemoryBytes <= free {
		return "", err
	}
	return fmt.Sprintf("the old and the new version run together during the switch. The new one can use %d MiB, but %s has only %d MiB left after all limits and the reserve. The host can run out of memory",
		app.Container.MemoryBytes>>20, node.Name, free>>20), nil
}

// observedMemory adds the limits of the observed workloads. One without a limit counts with its
// recorded peak. The ones that a plan takes over count elsewhere.
func (c *Controller) observedMemory(ctx context.Context, tx *store.Tx, nodeID string, takenOver map[string]bool) (total int64, missing bool, err error) {
	known, err := tx.Observed(nodeID)
	if err != nil {
		return 0, false, err
	}
	var unlimited []string
	for _, observed := range known {
		switch {
		case observed.Workload.State == model.ObservedMissing, takenOver[observed.Workload.RuntimeID]:
		case observed.Workload.MemoryLimitBytes > 0:
			total += observed.Workload.MemoryLimitBytes
		default:
			unlimited = append(unlimited, observed.Workload.Key)
		}
	}
	peaks, err := c.memoryPeaks(ctx, nodeID, unlimited)
	for _, peak := range peaks {
		total += peak
	}
	return total, len(peaks) < len(unlimited), err
}

// memoryPeaks returns the highest recorded use of each target. One without records is absent.
func (c *Controller) memoryPeaks(ctx context.Context, nodeID string, targets []string) (map[string]int64, error) {
	peaks, now := map[string]int64{}, time.Now()
	for step, length := range map[time.Duration]time.Duration{metricstore.Hour: peakTime, metricstore.TenSeconds: time.Hour} {
		// A small group keeps the answer below the limit of points.
		for start := 0; start < len(targets); start += 50 {
			series, err := c.metrics.Query(ctx, metricstore.Request{
				NodeID: nodeID, Targets: targets[start:min(start+50, len(targets))], Names: []string{"memory.peak"},
				From: now.Add(-length), To: now, Step: step,
			}, now)
			if err != nil {
				return nil, err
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
	return peaks, nil
}
