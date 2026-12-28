package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

// BackupProgress is what the agent did for one request.
type BackupProgress struct {
	Request model.BackupRequest `json:"request"`
	// Swapping means that the restore can have moved files. It must then be completed.
	Swapping bool   `json:"swapping,omitempty"`
	Done     bool   `json:"done,omitempty"`
	Error    string `json:"error,omitempty"`
}

// SaveBackupPlan replaces the plan, so backups also run without the controller. It forgets the finished requests that
// the controller no longer names.
func (s *Store) SaveBackupPlan(ctx context.Context, plan model.BackupPlan) error {
	content, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	saved, err := s.BackupProgress(ctx)
	if err != nil {
		return err
	}
	for _, request := range plan.Requests {
		delete(saved, request.ID)
	}
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error {
		for id, progress := range saved {
			if !progress.Done {
				continue
			}
			if _, err := transaction.Exec("DELETE FROM backup_requests WHERE id = ?", id); err != nil {
				return err
			}
		}
		_, err := transaction.Exec("INSERT INTO backup_plan VALUES (1, ?) ON CONFLICT (one) DO UPDATE SET content = excluded.content", string(content))
		return err
	})
}

// BackupPlan returns the saved plan.
func (s *Store) BackupPlan(ctx context.Context) (plan model.BackupPlan, err error) {
	var content string
	err = s.database.QueryRowContext(ctx, "SELECT content FROM backup_plan").Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal([]byte(content), &plan)
}

// SaveBackupStatus saves what the agent knows about one repository.
func (s *Store) SaveBackupStatus(ctx context.Context, status model.BackupStatus) error {
	return s.saveBackup(ctx, "INSERT INTO backup_statuses VALUES (?, ?) ON CONFLICT (path) DO UPDATE SET content = excluded.content", status.Path, status)
}

// BackupStatuses returns the saved states by the path of their repository.
func (s *Store) BackupStatuses(ctx context.Context) (map[string]model.BackupStatus, error) {
	return readBackups[model.BackupStatus](ctx, s.database, "SELECT path, content FROM backup_statuses")
}

// SaveBackupProgress saves the progress of one request.
func (s *Store) SaveBackupProgress(ctx context.Context, progress BackupProgress) error {
	return s.saveBackup(ctx, "INSERT INTO backup_requests VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET content = excluded.content", progress.Request.ID, progress)
}

// BackupProgress returns the progress of the requests by their ID.
func (s *Store) BackupProgress(ctx context.Context) (map[string]BackupProgress, error) {
	return readBackups[BackupProgress](ctx, s.database, "SELECT id, content FROM backup_requests")
}

func (s *Store) saveBackup(ctx context.Context, statement, key string, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.database.ExecContext(ctx, statement, key, string(content))
	return err
}

func readBackups[T any](ctx context.Context, database *sql.DB, query string) (map[string]T, error) {
	rows, err := database.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]T{}
	for rows.Next() {
		var key, content string
		if err := rows.Scan(&key, &content); err != nil {
			return nil, err
		}
		var value T
		if err := json.Unmarshal([]byte(content), &value); err != nil {
			return nil, err
		}
		result[key] = value
	}
	return result, rows.Err()
}
