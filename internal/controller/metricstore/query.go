package metricstore

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

// Steps between two points.
const (
	TenSeconds = metrics.Interval
	Minute     = time.Minute
	Hour       = time.Hour
)

const (
	maximumSlots  = 2_000
	maximumPoints = 20_000
)

// arrival is how long after its start a slot can still be without its sample. The first
// minute of an hour reaches the disk with the next save.
var arrival = map[time.Duration]time.Duration{TenSeconds: TenSeconds, Minute: 80 * time.Second, Hour: 150 * time.Second}

// ErrTooLarge means that the answer would have too many points.
var ErrTooLarge = errors.New("the answer has too many points. Ask for a shorter time, fewer metrics or a larger resolution")

// Request selects the metrics of one node.
type Request struct {
	NodeID string
	// Targets are metrics.Node, workload IDs or keys of discovered workloads.
	Targets []string
	// Names without an instance select every instance. Empty selects all metrics.
	Names    []string
	From, To time.Time
	Step     time.Duration
}

// Series is one metric of one target.
type Series struct {
	Target string
	Name   string
	Points []Point
}

// Point is a value, or a gap with its reason. At is the start of its time.
type Point struct {
	At time.Time
	metrics.Reading
}

// slot is one step of the answer. Its frame is nil without a sample.
type slot struct {
	start time.Time
	frame metrics.Frame
	gap   metrics.Gap
}

// Query returns the series. Every missing value has a reason.
func (s *Store) Query(ctx context.Context, request Request, now time.Time) ([]Series, error) {
	slots, err := request.slots(now)
	if err != nil {
		return nil, err
	}
	if request.Step == TenSeconds {
		err = s.fillLive(request.NodeID, slots)
	} else {
		err = s.fillAverages(ctx, request, slots)
	}
	if err != nil {
		return nil, err
	}
	s.mutex.Lock()
	recorded := s.recordedSince(request.Step, now)
	for index := range slots {
		if start := slots[index].start; slots[index].frame == nil {
			slots[index].gap = s.gap(request.NodeID, start, start.Add(request.Step), recorded)
		}
	}
	s.mutex.Unlock()
	var result []Series
	for _, target := range request.Targets {
		for _, name := range names(slots, target, request.Names) {
			if (len(result)+1)*len(slots) > maximumPoints {
				return nil, ErrTooLarge
			}
			result = append(result, series(slots, target, name))
		}
	}
	return result, nil
}

// slots leaves out the newest time, whose sample may still be on its way.
func (r Request) slots(now time.Time) ([]slot, error) {
	last := now.Add(-arrival[r.Step])
	if r.To.Before(last) {
		last = r.To
	}
	first := r.From.Truncate(r.Step)
	if last.Sub(first)/r.Step >= maximumSlots {
		return nil, ErrTooLarge
	}
	var slots []slot
	for start := first; start.Before(last); start = start.Add(r.Step) {
		slots = append(slots, slot{start: start})
	}
	return slots, nil
}

// fillLive gives each slot the last sample before its end. The window is longer than the
// interval, so a small delay of one sample makes no gap.
func (s *Store) fillLive(nodeID string, slots []slot) error {
	s.mutex.Lock()
	var live []sample
	if node := s.nodes[nodeID]; node != nil {
		live = slices.Clone(node.live)
	}
	s.mutex.Unlock()
	next := 0
	for index := range slots {
		end := slots[index].start.Add(TenSeconds)
		for next < len(live) && !live[next].at.After(end) {
			next++
		}
		if next == 0 || end.Sub(live[next-1].at) >= TenSeconds*3/2 {
			continue
		}
		frame, err := metrics.Decode(live[next-1].content)
		if err != nil {
			return err
		}
		slots[index].frame = frame
	}
	return nil
}

func (s *Store) fillAverages(ctx context.Context, request Request, slots []slot) error {
	if len(slots) == 0 {
		return nil
	}
	first, step := slots[0].start.Unix(), int64(request.Step/time.Second)
	put := func(start int64, frame metrics.Frame) { slots[(start-first)/step].frame = frame }
	// The minutes in memory come first. A save in between then only repeats them.
	for start, content := range s.unsaved(request, first, first+step*int64(len(slots))) {
		frame, err := metrics.Decode(content)
		if err != nil {
			return err
		}
		put(start, frame)
	}
	return sqlite.Transaction(ctx, s.database, func(tx *sql.Tx) error {
		return readAverages(tx, int(step), request.NodeID, first, first+step*int64(len(slots)), put)
	})
}

func (s *Store) unsaved(request Request, from, to int64) map[int64][]byte {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	node := s.nodes[request.NodeID]
	if node == nil || request.Step != Minute {
		return nil
	}
	minutes := maps.Clone(node.minutes)
	maps.DeleteFunc(minutes, func(start int64, _ []byte) bool { return start < from || start >= to })
	return minutes
}

// names returns the metrics of a target. A target without samples still gets its main metrics,
// so that a chart can show the reason of the gap.
func names(slots []slot, target string, wanted []string) []string {
	found := map[string]bool{}
	for _, slot := range slots {
		for name := range slot.frame[target] {
			base, _, _ := strings.Cut(name, ":")
			if len(wanted) == 0 || slices.Contains(wanted, name) || slices.Contains(wanted, base) {
				found[name] = true
			}
		}
	}
	main := wanted
	if len(wanted) == 0 && target == metrics.Node {
		main = []string{"cpu.user", "memory.used"}
	} else if len(wanted) == 0 {
		main = []string{"cpu.use", "memory.used"}
	}
	for _, name := range main {
		instance := func(known string) bool { return known == name || strings.HasPrefix(known, name+":") }
		if !slices.ContainsFunc(slices.Collect(maps.Keys(found)), instance) {
			found[name] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

func series(slots []slot, target, name string) Series {
	result := Series{Target: target, Name: name, Points: make([]Point, len(slots))}
	for index, slot := range slots {
		point := Point{At: slot.start}
		set, sampled := slot.frame[target]
		reading, found := set[name]
		switch {
		case slot.frame == nil:
			point.Reading = metrics.Missing(slot.gap)
		case !sampled: // for example before the user observed the workload
			point.Reading = metrics.Missing(metrics.GapNotRecorded)
		case !found:
			point.Reading = metrics.Missing(metrics.GapNotSupported)
		default:
			point.Reading = reading
		}
		result.Points[index] = point
	}
	return result
}

// Hours calls use with the averages of each hour since a time, the oldest first.
func (s *Store) Hours(ctx context.Context, nodeID string, from time.Time, use func(start time.Time, frame metrics.Frame)) error {
	return sqlite.Transaction(ctx, s.database, func(tx *sql.Tx) error {
		return readAverages(tx, int(Hour/time.Second), nodeID, from.Unix(), math.MaxInt64, func(start int64, frame metrics.Frame) { use(time.Unix(start, 0), frame) })
	})
}
