package metricstore

import (
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

// period is a time in which something was true. An open period has no end.
type period struct{ start, end time.Time }

func (p period) overlaps(from, to time.Time) bool {
	return p.start.Before(to) && (p.end.IsZero() || p.end.After(from))
}

func (p period) endSeconds() int64 {
	if p.end.IsZero() {
		return 0
	}
	return p.end.Unix()
}

// Announce opens a sleep that ends with the next sample of the node.
func (s *Store) Announce(nodeID string, at time.Time) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.node(nodeID).sleep(period{start: at})
}

// AddSleep takes a sleep that the agent measured with its clocks.
func (s *Store) AddSleep(nodeID string, from, to, now time.Time) {
	if !from.Before(to) || to.After(now) || now.Sub(to) > hoursKept {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.node(nodeID).sleep(period{from, to})
}

// sleep joins the new period with those that it overlaps, because an announced sleep is also
// measured, and a new session repeats the last ones.
func (n *node) sleep(added period) {
	n.sleeps = slices.DeleteFunc(n.sleeps, func(known period) bool {
		until := added.end
		if until.IsZero() {
			until = added.start.Add(time.Second)
		}
		if !known.overlaps(added.start, until) {
			return false
		}
		if known.start.Before(added.start) {
			added.start = known.start
		}
		if known.end.After(added.end) {
			added.end = known.end
		}
		return true
	})
	n.sleeps = append(n.sleeps, added)
	n.sleepsChange = true
}

// wake ends an announced sleep.
func (n *node) wake(at time.Time) {
	for index := range n.sleeps {
		if n.sleeps[index].end.IsZero() && at.After(n.sleeps[index].start) {
			n.sleeps[index].end = at
			n.sleepsChange = true
		}
	}
}

// recordedSince returns the start of the time for which the store can have samples.
func (s *Store) recordedSince(step time.Duration, now time.Time) time.Time {
	switch step {
	case TenSeconds:
		since := now.Add(-liveKept)
		if started := s.runs[len(s.runs)-1].start; started.After(since) {
			return started // a restart forgets the live samples
		}
		return since
	case Minute:
		return now.Add(-minutesKept)
	}
	return now.Add(-hoursKept)
}

// gap returns why a node has no sample in a time. The caller holds the mutex.
func (s *Store) gap(nodeID string, from, to, recorded time.Time) metrics.Gap {
	overlaps := func(p period) bool { return p.overlaps(from, to) }
	if node := s.nodes[nodeID]; node != nil && slices.ContainsFunc(node.sleeps, overlaps) {
		return metrics.GapAsleep
	}
	if to.After(recorded) && slices.ContainsFunc(s.runs, overlaps) {
		return metrics.GapOffline
	}
	return metrics.GapNotRecorded
}

// Power summarizes announced and measured host sleeps. Sampled hours bound the awake estimate.
type Power struct {
	Awake, Asleep time.Duration
	Resumes       []time.Time
}

// PowerSince clips sleep intervals to the window. Hours without a sample never add awake time.
func (s *Store) PowerSince(nodeID string, from, to time.Time, hours []time.Time) Power {
	s.mutex.Lock()
	var sleeps []period
	if n := s.nodes[nodeID]; n != nil {
		sleeps = slices.Clone(n.sleeps)
	}
	s.mutex.Unlock()
	var p Power
	for _, sample := range hours {
		if !sample.Before(from) && sample.Before(to) {
			p.Awake += min(time.Hour, to.Sub(sample))
		}
	}
	slices.SortFunc(sleeps, func(a, b period) int { return a.start.Compare(b.start) })
	for _, sleep := range sleeps {
		if !sleep.overlaps(from, to) {
			continue
		}
		start, end := sleep.start, sleep.end
		if start.Before(from) {
			start = from
		}
		if end.IsZero() || end.After(to) {
			end = to
		} else {
			p.Resumes = append(p.Resumes, end)
		}
		p.Asleep += end.Sub(start)
		index, _ := slices.BinarySearchFunc(hours, start.Truncate(time.Hour), time.Time.Compare)
		for _, sample := range hours[index:] {
			if !sample.Before(end) {
				break
			}
			if sample.Before(from) {
				continue
			}
			p.Awake -= min(sample.Add(time.Hour).Sub(start), end.Sub(sample), end.Sub(start), time.Hour)
		}
	}
	return p
}

// NearResumes counts separate resumes followed by an app wake in the next minute.
func (p Power) NearResumes(idle Idle) int {
	count := 0
	times := idle.WakeTimes
	for _, at := range p.Resumes {
		index, _ := slices.BinarySearchFunc(times, at, time.Time.Compare)
		if index < len(times) && times[index].Sub(at) < time.Minute {
			count++
			times = times[index+1:]
		}
	}
	return count
}
