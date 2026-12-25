package observe

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

// counters are values that only grow, in the unit of the metric times seconds.
type counters map[string]float64

// percent turns seconds of activity into the counter of a percentage.
func percent(seconds float64) float64 { return seconds * 100 }

// maximumStep is the longest time over which a rate still means something.
const maximumStep = 3 * metrics.Interval

// baseline is the last reading of the counters of one target.
type baseline struct {
	at time.Time
	// identity changes when the counters start again, such as after a restart of a container.
	identity string
	counters counters
}

// rates adds the change per second of each counter to the set and returns the new baseline.
func (b baseline) rates(set metrics.Set, now time.Time, identity string, current counters) baseline {
	elapsed := now.Sub(b.at)
	usable := b.identity == identity && elapsed > 0 && elapsed <= maximumStep && wall(b.at, now) <= maximumStep
	for name, value := range current {
		previous, known := b.counters[name]
		if !usable || !known || value < previous {
			set[name] = metrics.Missing(metrics.GapNewBaseline)
			continue
		}
		set[name] = metrics.Value((value - previous) / elapsed.Seconds())
	}
	return baseline{at: now, identity: identity, counters: current}
}

// wall returns the time by the wall clock. The monotonic clock stops while the host sleeps.
func wall(from, to time.Time) time.Duration { return to.Round(0).Sub(from.Round(0)) }
