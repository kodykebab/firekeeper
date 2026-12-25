package store

import (
	"encoding/json"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Observed is an existing workload that the user chose to observe. It holds the last state
// that the agent saw.
type Observed struct {
	ID       string
	NodeID   string
	Workload model.Discovered
	SeenAt   time.Time
}

// SaveObserved adds the workload or updates its last state.
func (t *Tx) SaveObserved(observed Observed) error {
	content, err := json.Marshal(observed.Workload)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec("INSERT INTO observed VALUES (?, ?, ?, ?) ON CONFLICT (id) DO UPDATE SET description = excluded.description, seen_at = excluded.seen_at",
		observed.ID, observed.NodeID, string(content), milliseconds(observed.SeenAt))
	return err
}

// DeleteObserved forgets the workload. It does not touch the workload itself.
func (t *Tx) DeleteObserved(id string) error {
	return t.exec(ErrNotFound, "DELETE FROM observed WHERE id = ?", id)
}

// Observed returns the observed workloads of a node.
func (t *Tx) Observed(nodeID string) ([]Observed, error) {
	rows, err := t.tx.Query("SELECT id, node_id, description, seen_at FROM observed WHERE node_id = ? ORDER BY id", nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Observed
	for rows.Next() {
		var observed Observed
		var description string
		var seenAt int64
		if err := rows.Scan(&observed.ID, &observed.NodeID, &description, &seenAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(description), &observed.Workload); err != nil {
			return nil, err
		}
		observed.SeenAt = timeOf(seenAt)
		result = append(result, observed)
	}
	return result, rows.Err()
}
