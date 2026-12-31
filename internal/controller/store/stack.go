package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Stack is one saved stack.
type Stack struct {
	Placement model.Placement
	Name      string
	NodeID    string
	Revision  uint64
	Volumes   []model.Volume
	// Backup is nil for a stack without backups.
	Backup *model.BackupPolicy
	Links  []model.Link
	// Previews is how many open pull requests get a copy of the stack.
	Previews int
	// ReplaceOnUnreachable lets another node run a second copy when the node of the stack is lost.
	ReplaceOnUnreachable bool
}

// Workload is one saved intent with the last observation.
type Workload struct {
	NodeID string
	Intent model.Intent
	Hash   string
	// Status is the last known state. It is never fresh by itself.
	Status     model.WorkloadStatus
	ObservedAt time.Time
}

// Stack returns one stack, or ErrNotFound.
func (t *Tx) Stack(name string) (Stack, error) {
	stack := Stack{Name: name}
	var placement string
	err := t.tx.QueryRow("SELECT node_id, revision, previews, replace_on_unreachable, placement FROM stacks WHERE name = ?", name).Scan(&stack.NodeID, &stack.Revision, &stack.Previews, &stack.ReplaceOnUnreachable, &placement)
	if err != nil {
		return Stack{}, found(err)
	}
	if err = json.Unmarshal([]byte(placement), &stack.Placement); err != nil {
		return Stack{}, err
	}
	if stack.Backup, err = t.backupPolicy(name); err != nil {
		return Stack{}, err
	}
	if stack.Links, err = t.stackLinks(name); err != nil {
		return Stack{}, err
	}
	rows, err := t.tx.Query("SELECT name, directory, filesystem_uuid, managed, existing, preview FROM volumes WHERE stack = ? ORDER BY name", name)
	if err != nil {
		return Stack{}, err
	}
	stack.Volumes, err = collect(rows, func(volume *model.Volume) []any {
		return []any{&volume.Name, &volume.Directory, &volume.FilesystemUUID, &volume.Managed, &volume.Existing, &volume.Preview}
	})
	return stack, err
}

// StackNames returns the names of all stacks.
func (t *Tx) StackNames() ([]string, error) {
	rows, err := t.tx.Query("SELECT name FROM stacks ORDER BY name")
	if err != nil {
		return nil, err
	}
	return collect(rows, func(name *string) []any { return []any{name} })
}

// SaveStack saves a stack with the next revision. The caller read it at the expected revision,
// which is zero for a new stack.
func (t *Tx) SaveStack(stack Stack, expected uint64) error {
	placement, err := json.Marshal(stack.Placement)
	if err != nil {
		return err
	}
	if expected == 0 {
		err := t.exec(ErrVersion, "INSERT INTO stacks (name, node_id, revision, previews, replace_on_unreachable, placement) VALUES (?, ?, 1, ?, ?, ?) ON CONFLICT DO NOTHING",
			stack.Name, stack.NodeID, stack.Previews, stack.ReplaceOnUnreachable, string(placement))
		if err != nil {
			return err
		}
	} else if err := t.exec(ErrVersion, "UPDATE stacks SET revision = revision + 1, node_id = ?, previews = ?, replace_on_unreachable = ?, placement = ? WHERE name = ? AND revision = ?",
		stack.NodeID, stack.Previews, stack.ReplaceOnUnreachable, string(placement), stack.Name, expected); err != nil {
		return err
	}
	if err := errors.Join(t.saveBackupPolicy(stack.Name, stack.Backup), t.saveLinks(stack.Name, stack.Links)); err != nil {
		return err
	}
	if _, err := t.tx.Exec("DELETE FROM volumes WHERE stack = ?", stack.Name); err != nil {
		return err
	}
	for _, volume := range stack.Volumes {
		if _, err := t.tx.Exec("INSERT INTO volumes VALUES (?, ?, ?, ?, ?, ?, ?)", stack.Name, volume.Name, volume.Directory, volume.FilesystemUUID, volume.Managed, volume.Existing, volume.Preview); err != nil {
			return err
		}
	}
	return nil
}

// TouchStack raises the revision, if nobody else raised it since.
func (t *Tx) TouchStack(name string, expected uint64) error {
	return t.exec(ErrVersion, "UPDATE stacks SET revision = revision + 1 WHERE name = ? AND revision = ?", name, expected)
}

const selectWorkload = `
	SELECT node_id, workloads.id, generation, hash, content, COALESCE(status, '{}'), COALESCE(observed_at, 0)
	FROM workloads JOIN stacks ON stacks.name = stack LEFT JOIN observations ON workload_id = workloads.id `

// Workload returns one workload, or ErrNotFound.
func (t *Tx) Workload(id string) (Workload, error) {
	workloads, err := t.workloads(selectWorkload+"WHERE workloads.id = ?", id)
	if err == nil && len(workloads) == 0 {
		return Workload{}, ErrNotFound
	}
	if err != nil {
		return Workload{}, err
	}
	return workloads[0], nil
}

// Workloads returns the workloads of a stack, or all workloads for an empty name.
func (t *Tx) Workloads(stack string) ([]Workload, error) {
	return t.workloads(selectWorkload+"WHERE ? IN ('', stack) ORDER BY stack, workloads.name", stack)
}

// NodeWorkloads returns the workloads of a node.
func (t *Tx) NodeWorkloads(nodeID string) ([]Workload, error) {
	return t.workloads(selectWorkload+"WHERE node_id = ? ORDER BY workloads.id", nodeID)
}

func (t *Tx) workloads(query string, values ...any) ([]Workload, error) {
	rows, err := t.tx.Query(query, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var workloads []Workload
	for rows.Next() {
		var workload Workload
		var encoded model.EncodedIntent
		var status string
		var observedAt int64
		if err := rows.Scan(&workload.NodeID, &encoded.WorkloadID, &encoded.Generation, &encoded.Hash, &encoded.Content, &status, &observedAt); err != nil {
			return nil, err
		}
		if workload.Intent, err = encoded.Decode(); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(status), &workload.Status); err != nil {
			return nil, err
		}
		workload.Hash, workload.ObservedAt = encoded.Hash, timeOf(observedAt)
		workloads = append(workloads, workload)
	}
	return workloads, rows.Err()
}

// SaveIntent saves the next generation of a workload, supersedes its unfinished job and
// creates a new job. It returns the job ID.
func (t *Tx) SaveIntent(intent model.Intent, kind string) (string, error) {
	encoded, err := model.NewEncodedIntent(intent)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if intent.Generation == 1 {
		_, err = t.tx.Exec("INSERT INTO workloads VALUES (?, ?, ?, 1, ?, ?)", intent.WorkloadID, intent.Stack, intent.Name, encoded.Hash, encoded.Content)
	} else {
		err = t.exec(ErrVersion, "UPDATE workloads SET generation = ?, hash = ?, content = ? WHERE id = ? AND generation = ?",
			intent.Generation, encoded.Hash, encoded.Content, intent.WorkloadID, intent.Generation-1)
	}
	if err != nil {
		return "", err
	}
	// The stack can come back to a node that did not delete the old copy yet. This generation replaces the removal.
	if _, err := t.tx.Exec("DELETE FROM old_copies WHERE workload_id = ? AND node_id = (SELECT node_id FROM stacks WHERE name = ?)", intent.WorkloadID, intent.Stack); err != nil {
		return "", err
	}
	return t.createJob(intent, kind)
}

// DeleteWorkload forgets a workload whose removal the agent confirmed. It also deletes a stack
// without workloads.
func (t *Tx) DeleteWorkload(intent model.Intent) error {
	if intent.Desired != model.DesiredRemoved {
		return errors.New("only a removed workload can be deleted")
	}
	return t.deleteWorkload(intent)
}

func (t *Tx) deleteWorkload(intent model.Intent) error {
	if err := t.exec(ErrVersion, "DELETE FROM workloads WHERE id = ? AND generation = ?", intent.WorkloadID, intent.Generation); err != nil {
		return err
	}
	_, err := t.tx.Exec("DELETE FROM stacks WHERE name = ? AND NOT EXISTS (SELECT 1 FROM workloads WHERE stack = stacks.name)", intent.Stack)
	return err
}

// SaveObservation saves the last known state of a workload.
func (t *Tx) SaveObservation(status model.WorkloadStatus, at time.Time) error {
	content, err := json.Marshal(status)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(`INSERT INTO observations VALUES (?, ?, ?)
		ON CONFLICT (workload_id) DO UPDATE SET status = excluded.status, observed_at = excluded.observed_at`,
		status.WorkloadID, string(content), milliseconds(at))
	return err
}

// collect reads all rows into values. The function returns the targets for one row.
func collect[T any](rows *sql.Rows, targets func(*T) []any) ([]T, error) {
	defer rows.Close()
	var values []T
	for rows.Next() {
		var value T
		if err := rows.Scan(targets(&value)...); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
