// Package metricstore keeps the metrics of all nodes: ten-second samples in memory, and the
// averages of minutes and hours in metrics.db.
package metricstore

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

const (
	liveKept    = time.Hour
	minutesKept = 7 * 24 * time.Hour
	hoursKept   = 90 * 24 * time.Hour
	// maximumAge is what an agent can keep while the controller is away, and some margin.
	maximumAge     = 25 * time.Hour
	maximumPending = int(maximumAge / time.Minute)
	closeTimeout   = 10 * time.Second
)

// Times are seconds since 1970. An end of zero means that the period is still open.
var migrations = []string{`
CREATE TABLE averages (
	seconds INTEGER NOT NULL,
	node_id TEXT NOT NULL,
	start INTEGER NOT NULL,
	content BLOB NOT NULL,
	PRIMARY KEY (seconds, node_id, start)
) STRICT;

CREATE TABLE sleeps (
	node_id TEXT NOT NULL,
	start INTEGER NOT NULL,
	end INTEGER NOT NULL
) STRICT;

CREATE TABLE runs (
	start INTEGER PRIMARY KEY,
	end INTEGER NOT NULL
) STRICT;
`, `
CREATE TABLE wakes (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL,
	workload_id TEXT NOT NULL,
	at INTEGER NOT NULL,
	milliseconds INTEGER NOT NULL
) STRICT;
CREATE INDEX wakes_of_node ON wakes (node_id, at);
-- The seconds of an hour, because an hour of all metrics is slow to decode.
CREATE TABLE idle_hours (
	node_id TEXT NOT NULL,
	start INTEGER NOT NULL,
	workload_id TEXT NOT NULL,
	asleep INTEGER NOT NULL,
	awake INTEGER NOT NULL,
	PRIMARY KEY (node_id, start, workload_id)
) STRICT, WITHOUT ROWID;
`}

// Store is the only user of metrics.db.
type Store struct {
	database *sql.DB
	// saving allows one save at a time.
	saving    sync.Mutex
	trimmedAt time.Time

	mutex sync.Mutex
	nodes map[string]*node
	// runs holds the times in which a controller ran. The last one is this controller.
	runs []period
}

type node struct {
	live []sample
	// minutes holds what is not on disk yet, by the start of the minute.
	minutes      map[int64][]byte
	sleeps       []period
	sleepsChange bool
	// wakes holds what is not on disk yet, by ID.
	wakes map[string]Wake
}

type sample struct {
	at      time.Time
	content []byte
}

// Open opens or creates the database and starts a new run.
func Open(path string, now time.Time) (*Store, error) {
	database, err := sqlite.OpenRelaxed(path, migrations)
	if err != nil {
		return nil, err
	}
	store := &Store{database: database, nodes: map[string]*node{}}
	if err := store.load(now); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return store, nil
}

// Close saves the last minutes and closes the database.
func (s *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	return errors.Join(s.Save(ctx, time.Now()), sqlite.Close(s.database))
}

// AddLive takes a ten-second sample. It also proves that the host is awake.
func (s *Store) AddLive(nodeID string, at time.Time, content []byte) error {
	if _, err := metrics.Decode(content); err != nil {
		return err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	node := s.node(nodeID)
	if last := len(node.live) - 1; last >= 0 && !at.After(node.live[last].at) {
		return nil
	}
	node.live = append(node.live, sample{at, content})
	old, _ := slices.BinarySearchFunc(node.live, at.Add(-liveKept), func(s sample, t time.Time) int { return s.at.Compare(t) })
	node.live = slices.Delete(node.live, 0, old)
	node.wake(at)
	return nil
}

// AddMinute takes the average of the minute that starts closest to the time. The first
// average of a minute stays.
func (s *Store) AddMinute(nodeID string, at, now time.Time, content []byte) error {
	if age := now.Sub(at); age < 0 || age > maximumAge {
		return errors.New("the age of a minute is not valid")
	}
	if _, err := metrics.Decode(content); err != nil {
		return err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	node, start := s.node(nodeID), at.Round(time.Minute).Unix()
	if _, known := node.minutes[start]; !known && len(node.minutes) < maximumPending {
		node.minutes[start] = content
	}
	return nil
}

// Save writes everything new in one transaction and deletes what is too old.
func (s *Store) Save(ctx context.Context, now time.Time) error {
	s.saving.Lock()
	defer s.saving.Unlock()
	pending := s.pending(now)
	trim := now.Sub(s.trimmedAt) > time.Hour
	err := sqlite.Transaction(ctx, s.database, func(tx *sql.Tx) error {
		for nodeID, changes := range pending.nodes {
			if err := saveNode(tx, nodeID, changes); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO runs VALUES (?, ?) ON CONFLICT DO UPDATE SET end = excluded.end", pending.run.start.Unix(), now.Unix()); err != nil {
			return err
		}
		if trim {
			return deleteOld(tx, now)
		}
		return nil
	})
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if err != nil {
		for nodeID, changes := range pending.nodes {
			s.nodes[nodeID].sleepsChange = s.nodes[nodeID].sleepsChange || changes.sleeps != nil
		}
		return err
	}
	if trim {
		s.trimmedAt = now
	}
	for nodeID, changes := range pending.nodes {
		for start := range changes.minutes {
			delete(s.nodes[nodeID].minutes, start)
		}
		for id := range changes.wakes {
			delete(s.nodes[nodeID].wakes, id)
		}
	}
	return nil
}

type pendingChanges struct {
	run   period
	nodes map[string]pendingNode
}

type pendingNode struct {
	minutes map[int64][]byte
	// sleeps is nil when they did not change.
	sleeps []period
	wakes  map[string]Wake
}

func (s *Store) pending(now time.Time) pendingChanges {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	changes := pendingChanges{run: s.runs[len(s.runs)-1], nodes: map[string]pendingNode{}}
	for nodeID, node := range s.nodes {
		saved := pendingNode{minutes: maps.Clone(node.minutes), wakes: maps.Clone(node.wakes)}
		if node.sleepsChange {
			node.sleeps = slices.DeleteFunc(node.sleeps, func(p period) bool { return !p.end.IsZero() && now.Sub(p.end) > hoursKept })
			saved.sleeps, node.sleepsChange = append([]period{}, node.sleeps...), false
		}
		changes.nodes[nodeID] = saved
	}
	return changes
}

func saveNode(tx *sql.Tx, nodeID string, changes pendingNode) error {
	if err := saveWakes(tx, nodeID, changes.wakes); err != nil {
		return err
	}
	hours := map[int64]bool{}
	for start, content := range changes.minutes {
		result, err := tx.Exec("INSERT INTO averages VALUES (60, ?, ?, ?) ON CONFLICT DO NOTHING", nodeID, start, content)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count == 1 {
			hours[start-start%3600] = true
		}
	}
	for hour := range hours {
		if err := saveHour(tx, nodeID, hour); err != nil {
			return err
		}
	}
	if changes.sleeps == nil {
		return nil
	}
	if _, err := tx.Exec("DELETE FROM sleeps WHERE node_id = ?", nodeID); err != nil {
		return err
	}
	for _, sleep := range changes.sleeps {
		if _, err := tx.Exec("INSERT INTO sleeps VALUES (?, ?, ?)", nodeID, sleep.start.Unix(), sleep.endSeconds()); err != nil {
			return err
		}
	}
	return nil
}

// saveHour computes an hour from its minutes, also when some of them came late.
func saveHour(tx *sql.Tx, nodeID string, hour int64) error {
	var average metrics.Average
	err := readAverages(tx, 60, nodeID, hour, hour+3600, func(_ int64, frame metrics.Frame) { average.Add(frame) })
	if err != nil {
		return err
	}
	frame := average.Frame()
	if err := saveIdleHour(tx, nodeID, hour, frame); err != nil {
		return err
	}
	content, err := frame.Encode()
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO averages VALUES (3600, ?, ?, ?) ON CONFLICT DO UPDATE SET content = excluded.content", nodeID, hour, content)
	return err
}

func readAverages(tx *sql.Tx, seconds int, nodeID string, from, to int64, use func(start int64, frame metrics.Frame)) error {
	rows, err := tx.Query("SELECT start, content FROM averages WHERE seconds = ? AND node_id = ? AND start >= ? AND start < ? ORDER BY start", seconds, nodeID, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var start int64
		var content []byte
		if err := rows.Scan(&start, &content); err != nil {
			return err
		}
		frame, err := metrics.Decode(content)
		if err != nil {
			return err
		}
		use(start, frame)
	}
	return rows.Err()
}

func deleteOld(tx *sql.Tx, now time.Time) error {
	for _, step := range []struct {
		statement string
		kept      time.Duration
	}{
		{"DELETE FROM averages WHERE seconds = 60 AND start < ?", minutesKept},
		{"DELETE FROM averages WHERE seconds = 3600 AND start < ?", hoursKept},
		{"DELETE FROM runs WHERE end < ?", hoursKept},
		{"DELETE FROM wakes WHERE at < ?", hoursKept},
		{"DELETE FROM idle_hours WHERE start < ?", hoursKept},
	} {
		if _, err := tx.Exec(step.statement, now.Add(-step.kept).Unix()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) node(id string) *node {
	if s.nodes[id] == nil {
		s.nodes[id] = &node{minutes: map[int64][]byte{}, wakes: map[string]Wake{}}
	}
	return s.nodes[id]
}

func (s *Store) load(now time.Time) error {
	runs, err := s.database.Query("SELECT '', start, end FROM runs ORDER BY start")
	if err != nil {
		return err
	}
	if err := eachPeriod(runs, func(_ string, run period) { s.runs = append(s.runs, run) }); err != nil {
		return err
	}
	s.runs = append(s.runs, period{start: now})
	sleeps, err := s.database.Query("SELECT node_id, start, end FROM sleeps ORDER BY start")
	if err != nil {
		return err
	}
	return eachPeriod(sleeps, func(nodeID string, sleep period) {
		node := s.node(nodeID)
		node.sleeps = append(node.sleeps, sleep)
	})
}

func eachPeriod(rows *sql.Rows, use func(string, period)) error {
	defer rows.Close()
	for rows.Next() {
		var nodeID string
		var start, end int64
		if err := rows.Scan(&nodeID, &start, &end); err != nil {
			return err
		}
		loaded := period{start: time.Unix(start, 0)}
		if end != 0 {
			loaded.end = time.Unix(end, 0)
		}
		use(nodeID, loaded)
	}
	return rows.Err()
}
