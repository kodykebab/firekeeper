package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// BackupTarget is a place for backups. The content is encrypted, because it can hold a key.
type BackupTarget struct {
	Name    string
	Content []byte
}

// BackupRepository holds the backups of one stack in one target. It outlives the stack.
type BackupRepository struct {
	Stack    string
	Target   string
	Path     string
	Password []byte // encrypted
	Status   model.BackupStatus
}

// BackupRequest is one request of a user with its result.
type BackupRequest struct {
	model.BackupRequest
	NodeID     string
	Target     string
	Actor      string
	CreatedAt  time.Time
	FinishedAt time.Time
	Error      string
}

// BackupTargets returns all targets.
func (t *Tx) BackupTargets() ([]BackupTarget, error) {
	rows, err := t.tx.Query("SELECT name, content FROM backup_targets ORDER BY name")
	if err != nil {
		return nil, err
	}
	return collect(rows, func(target *BackupTarget) []any { return []any{&target.Name, &target.Content} })
}

// SaveBackupTarget adds or replaces a target.
func (t *Tx) SaveBackupTarget(target BackupTarget) error {
	return t.exec(nil, "INSERT INTO backup_targets VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET content = excluded.content", target.Name, target.Content)
}

// RemoveBackupTarget forgets a target and the keys of its repositories.
func (t *Tx) RemoveBackupTarget(name string) error {
	for _, statement := range []string{"DELETE FROM backup_requests WHERE target = ?", "DELETE FROM backup_repositories WHERE target = ?"} {
		if _, err := t.tx.Exec(statement, name); err != nil {
			return err
		}
	}
	return t.exec(ErrNotFound, "DELETE FROM backup_targets WHERE name = ?", name)
}

// AddBackupRepository saves a new repository, unless the stack already has one in this target.
func (t *Tx) AddBackupRepository(repository BackupRepository) error {
	_, err := t.tx.Exec("INSERT INTO backup_repositories (stack, target, path, password) VALUES (?, ?, ?, ?) ON CONFLICT (stack, target) DO NOTHING",
		repository.Stack, repository.Target, repository.Path, repository.Password)
	return err
}

// BackupRepositories returns all repositories.
func (t *Tx) BackupRepositories() ([]BackupRepository, error) {
	rows, err := t.tx.Query("SELECT stack, target, path, password, status FROM backup_repositories ORDER BY stack, target")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repositories []BackupRepository
	for rows.Next() {
		var repository BackupRepository
		var status string
		if err := rows.Scan(&repository.Stack, &repository.Target, &repository.Path, &repository.Password, &status); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(status), &repository.Status); err != nil {
			return nil, err
		}
		repositories = append(repositories, repository)
	}
	return repositories, rows.Err()
}

// SaveBackupStatus saves what a node reported about a repository.
func (t *Tx) SaveBackupStatus(status model.BackupStatus) error {
	content, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return t.exec(ErrNotFound, "UPDATE backup_repositories SET status = ? WHERE path = ?", string(content), status.Path)
}

// AddBackupRequest saves a new request without the keys of its repository.
func (t *Tx) AddBackupRequest(request BackupRequest) error {
	request.Repository = model.BackupRepository{}
	content, err := json.Marshal(request.BackupRequest)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec("INSERT INTO backup_requests (id, node_id, stack, target, content, actor, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		request.ID, request.NodeID, request.Stack, request.Target, string(content), t.actor, milliseconds(t.now))
	return err
}

// BackupRequests returns the open requests and the newest finished one of each stack, the oldest first.
func (t *Tx) BackupRequests() ([]BackupRequest, error) {
	rows, err := t.tx.Query(`SELECT node_id, target, content, actor, created_at, finished_at, error FROM backup_requests AS request
		WHERE finished_at = 0 OR NOT EXISTS (SELECT 1 FROM backup_requests WHERE stack = request.stack AND finished_at > request.finished_at)
		ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var requests []BackupRequest
	for rows.Next() {
		var request BackupRequest
		var content string
		var createdAt, finishedAt int64
		if err := rows.Scan(&request.NodeID, &request.Target, &content, &request.Actor, &createdAt, &finishedAt, &request.Error); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &request.BackupRequest); err != nil {
			return nil, err
		}
		request.CreatedAt, request.FinishedAt = timeOf(createdAt), timeOf(finishedAt)
		requests = append(requests, request)
	}
	return requests, rows.Err()
}

// FinishBackupRequest saves the result of an open request of the node. It returns ErrNotFound for any other one.
func (t *Tx) FinishBackupRequest(id, nodeID, problem string) error {
	return t.exec(ErrNotFound, "UPDATE backup_requests SET finished_at = ?, error = ? WHERE id = ? AND node_id = ? AND finished_at = 0",
		milliseconds(t.now), problem, id, nodeID)
}

func (t *Tx) backupPolicy(stack string) (*model.BackupPolicy, error) {
	var content sql.NullString
	if err := t.tx.QueryRow("SELECT backup FROM stacks WHERE name = ?", stack).Scan(&content); err != nil || !content.Valid {
		return nil, err
	}
	policy := &model.BackupPolicy{}
	return policy, json.Unmarshal([]byte(content.String), policy)
}

func (t *Tx) saveBackupPolicy(stack string, policy *model.BackupPolicy) error {
	var content sql.NullString
	if policy != nil {
		encoded, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		content = sql.NullString{String: string(encoded), Valid: true}
	}
	return t.exec(errors.New("the stack is missing"), "UPDATE stacks SET backup = ? WHERE name = ?", content, stack)
}
