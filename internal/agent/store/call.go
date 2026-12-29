package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// CallKey names a call. A new schedule makes it a new call, so the old times do not count.
type CallKey struct{ WorkloadID, Path, Schedule string }

// CallRecord is what the agent remembers about a call.
type CallRecord struct {
	// CheckedAt is the time up to which the schedule is done.
	CheckedAt time.Time `json:"checked_at"`
	// WantedAt is set before the request goes out, so that a new agent does not send it again.
	WantedAt time.Time     `json:"wanted_at,omitzero"`
	MissedAt time.Time     `json:"missed_at,omitzero"`
	Last     model.TaskRun `json:"last,omitzero"`
}

// Calls returns the records of all calls.
func (s *Store) Calls(ctx context.Context) (map[CallKey]CallRecord, error) {
	rows, err := s.database.QueryContext(ctx, "SELECT workload_id, path, schedule, record FROM calls")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := map[CallKey]CallRecord{}
	for rows.Next() {
		var key CallKey
		var content string
		if err := rows.Scan(&key.WorkloadID, &key.Path, &key.Schedule, &content); err != nil {
			return nil, err
		}
		var record CallRecord
		if err := json.Unmarshal([]byte(content), &record); err != nil {
			return nil, fmt.Errorf("the record of the call %s: %w", key.Path, err)
		}
		records[key] = record
	}
	return records, rows.Err()
}

// SaveCall replaces the record of a call.
func (s *Store) SaveCall(ctx context.Context, key CallKey, record CallRecord) error {
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = s.database.ExecContext(ctx, `INSERT INTO calls VALUES (?, ?, ?, ?)
		ON CONFLICT (workload_id, path, schedule) DO UPDATE SET record = excluded.record`, key.WorkloadID, key.Path, key.Schedule, string(content))
	return err
}

// ForgetCall deletes the record of a call that no workload has anymore.
func (s *Store) ForgetCall(ctx context.Context, key CallKey) error {
	_, err := s.database.ExecContext(ctx, "DELETE FROM calls WHERE workload_id = ? AND path = ? AND schedule = ?", key.WorkloadID, key.Path, key.Schedule)
	return err
}
