package metricstore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

const (
	maximumPendingWakes = 10_000
	maximumWakeTime     = time.Hour
)

// Wake is one end of a sleep because somebody needed the workload.
type Wake struct {
	ID         string
	WorkloadID string
	At         time.Time
	Took       time.Duration
}

// Idle says how a workload slept.
type Idle struct {
	Asleep, Awake time.Duration
	// Wakes holds the time that each wake took, the shortest first.
	Wakes     []time.Duration
	WakeTimes []time.Time
}

// Percentile returns the time in which this percent of the wakes was over. It needs at least one wake.
func (i Idle) Percentile(percent int) time.Duration {
	return i.Wakes[max(0, (len(i.Wakes)*percent+99)/100-1)]
}

// AddWake takes a wake. The agent repeats some of them after a lost connection.
func (s *Store) AddWake(nodeID string, wake Wake, now time.Time) error {
	if age := now.Sub(wake.At); age < 0 || age > maximumAge || wake.Took < 0 || wake.Took > maximumWakeTime {
		return errors.New("the time of a wake is not valid")
	}
	if wake.ID == "" || len(wake.ID) > 36 || len(wake.WorkloadID) > 36 {
		return errors.New("the ID of a wake is not valid")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	node := s.node(nodeID)
	if len(node.wakes) >= maximumPendingWakes {
		return errors.New("the node has too many wakes")
	}
	node.wakes[wake.ID] = wake
	return nil
}

// Idle returns the sleep of each workload of a node, by workload ID. It counts whole hours after the start.
func (s *Store) Idle(ctx context.Context, nodeID string, from time.Time) (map[string]Idle, error) {
	from = from.Add(time.Hour - 1).Truncate(time.Hour)
	wakes := s.unsavedWakes(nodeID, from)
	result := map[string]Idle{}
	err := sqlite.Transaction(ctx, s.database, func(tx *sql.Tx) error {
		err := readIdleHours(tx, nodeID, from, result)
		if err != nil {
			return err
		}
		return readWakes(tx, nodeID, from, wakes)
	})
	if err != nil {
		return nil, err
	}
	for _, wake := range wakes {
		idle := result[wake.WorkloadID]
		idle.Wakes = append(idle.Wakes, wake.Took)
		idle.WakeTimes = append(idle.WakeTimes, wake.At)
		result[wake.WorkloadID] = idle
	}
	for _, idle := range result {
		slices.Sort(idle.Wakes)
		slices.SortFunc(idle.WakeTimes, time.Time.Compare)
	}
	return result, nil
}

func (s *Store) unsavedWakes(nodeID string, from time.Time) map[string]Wake {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	wakes := map[string]Wake{}
	if node := s.nodes[nodeID]; node != nil {
		for id, wake := range node.wakes {
			if !wake.At.Before(from) {
				wakes[id] = wake
			}
		}
	}
	return wakes
}

// readWakes adds the saved wakes. A repeated one has the same ID.
func readWakes(tx *sql.Tx, nodeID string, from time.Time, wakes map[string]Wake) error {
	rows, err := tx.Query("SELECT id, workload_id, milliseconds, at FROM wakes WHERE node_id = ? AND at >= ?", nodeID, from.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var wake Wake
		var milliseconds, seconds int64
		if err := rows.Scan(&wake.ID, &wake.WorkloadID, &milliseconds, &seconds); err != nil {
			return err
		}
		wake.At = time.Unix(seconds, 0)
		wake.Took = time.Duration(milliseconds) * time.Millisecond
		wakes[wake.ID] = wake
	}
	return rows.Err()
}

func readIdleHours(tx *sql.Tx, nodeID string, from time.Time, result map[string]Idle) error {
	rows, err := tx.Query("SELECT workload_id, sum(asleep), sum(awake) FROM idle_hours WHERE node_id = ? AND start >= ? GROUP BY workload_id", nodeID, from.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var workloadID string
		var asleep, awake int64
		if err := rows.Scan(&workloadID, &asleep, &awake); err != nil {
			return err
		}
		result[workloadID] = Idle{Asleep: time.Duration(asleep) * time.Second, Awake: time.Duration(awake) * time.Second}
	}
	return rows.Err()
}

func saveIdleHour(tx *sql.Tx, nodeID string, hour int64, frame metrics.Frame) error {
	for target, set := range frame {
		asleep, found := set[metrics.Asleep]
		if !found {
			continue
		}
		if _, err := tx.Exec("INSERT INTO idle_hours VALUES (?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET asleep = excluded.asleep, awake = excluded.awake",
			nodeID, hour, target, int64(asleep.Value), int64(set[metrics.Awake].Value)); err != nil {
			return err
		}
	}
	return nil
}

func saveWakes(tx *sql.Tx, nodeID string, wakes map[string]Wake) error {
	for _, wake := range wakes {
		if _, err := tx.Exec("INSERT INTO wakes VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING",
			wake.ID, nodeID, wake.WorkloadID, wake.At.Unix(), wake.Took.Milliseconds()); err != nil {
			return err
		}
	}
	return nil
}
