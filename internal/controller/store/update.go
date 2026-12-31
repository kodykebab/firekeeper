package store

import (
	"encoding/json"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// UpdateStep is what an update of an app waits for.
type UpdateStep string

const (
	UpdateScheduled UpdateStep = "SCHEDULED"
	UpdateCanceled  UpdateStep = "CANCELED"
	UpdateBackup    UpdateStep = "BACKUP"
	UpdateStart     UpdateStep = "START"
	UpdateReturn    UpdateStep = "RETURN" // to the old version and its data
	UpdateSuccess   UpdateStep = "SUCCESS"
	UpdateFailure   UpdateStep = "FAILURE"
)

// UpdateWindow binds a pending approval to the reviewed stack and its administrator.
type UpdateWindow struct {
	ID, DeviceID, NodeID, Architecture string
	Revision                           uint64
	Starts, Ends                       time.Time
}

// Update is the last update of an app in a stack.
type Update struct {
	Window *UpdateWindow `json:"window,omitempty"`
	Stack  string        `json:"stack"`
	App    string        `json:"app"`
	From   string        `json:"from"`
	To     string        `json:"to"`
	// Workloads holds what changes, by name.
	Workloads map[string]UpdatedWorkload `json:"workloads"`
	Step      UpdateStep                 `json:"step"`
	// RequestID is the backup or the restore that the step waits for. Empty means none.
	RequestID string `json:"request_id,omitempty"`
	// BackupID is the backup from before the update.
	BackupID  string    `json:"backup_id,omitempty"`
	Error     string    `json:"error,omitempty"`
	ChangedAt time.Time `json:"changed_at"`
}

// UpdatedWorkload is a workload that gets a new image.
type UpdatedWorkload struct {
	Old string `json:"old"`
	New string `json:"new"`
	// Generation is the one with the new image. Another one means that somebody else changed the workload.
	Generation uint64 `json:"generation,omitempty"`
	// Access is nil when the new version needs no more access.
	Access *UpdatedAccess `json:"access,omitempty"`
}

// UpdatedAccess is the access before and after an update.
type UpdatedAccess struct {
	Old model.Access `json:"old"`
	New model.Access `json:"new"`
}

// Finished reports whether the update has a result.
func (u Update) Finished() bool {
	return u.Step == UpdateSuccess || u.Step == UpdateFailure || u.Step == UpdateCanceled
}

// Update returns the latest attempt inside the current transaction.
func (t *Tx) Update(stack string) (Update, error) {
	var u Update
	var content string
	if err := t.tx.QueryRow("SELECT content FROM updates WHERE stack=?", stack).Scan(&content); err != nil {
		return u, found(err)
	}
	err := json.Unmarshal([]byte(content), &u)
	return u, err
}

// Updates returns the last update of each stack.
func (t *Tx) Updates() ([]Update, error) {
	rows, err := t.tx.Query("SELECT content FROM updates ORDER BY stack")
	if err != nil {
		return nil, err
	}
	contents, err := collect(rows, func(content *string) []any { return []any{content} })
	var updates []Update
	for _, content := range contents {
		var update Update
		if err := json.Unmarshal([]byte(content), &update); err != nil {
			return nil, err
		}
		updates = append(updates, update)
	}
	return updates, err
}

// SaveUpdate replaces the last update of the stack.
func (t *Tx) SaveUpdate(update Update) error {
	update.ChangedAt = t.now
	content, err := json.Marshal(update)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT INTO updates VALUES (?, ?) ON CONFLICT (stack) DO UPDATE SET content = excluded.content", update.Stack, string(content))
}
