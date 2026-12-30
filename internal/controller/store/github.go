package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Commit is the newest commit that Firekeeper tried to deploy for a workload.
type Commit struct {
	WorkloadID string `json:"-"`
	// Source is the configuration of the build. Another one needs a new build.
	Source  string    `json:"source"`
	ID      string    `json:"id"`
	TriedAt time.Time `json:"tried_at"`
	// WaitingFor describes the GitHub result still needed. TriedAt anchors the timeout across restarts.
	WaitingFor string `json:"waiting_for,omitempty"`
	// Unconfirmed blocks automatic deploys until a person checks what the command did.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// Problem says why the build failed. RetryAt is zero when a repeat would fail again.
	Problem string    `json:"problem,omitempty"`
	RetryAt time.Time `json:"retry_at,omitzero"`
	// Stopped means that a person ended the build.
	Stopped bool `json:"stopped,omitempty"`
	// Refusal says why Firekeeper cannot look for a newer commit.
	Refusal string `json:"refusal,omitempty"`
}

// Commits returns the commits by workload.
func (t *Tx) Commits() (map[string]Commit, error) {
	rows, err := t.tx.Query("SELECT workload_id, content FROM commits")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := map[string]Commit{}
	for rows.Next() {
		var commit Commit
		var content string
		if err := rows.Scan(&commit.WorkloadID, &content); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &commit); err != nil {
			return nil, err
		}
		commits[commit.WorkloadID] = commit
	}
	return commits, rows.Err()
}

// SaveCommit replaces the commit of a workload.
func (t *Tx) SaveCommit(commit Commit) error {
	content, err := json.Marshal(commit)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT OR REPLACE INTO commits (workload_id, content) VALUES (?, ?)", commit.WorkloadID, string(content))
}

// GitHubToken returns the encrypted token, or nil.
func (t *Tx) GitHubToken() (token []byte, err error) {
	err = t.tx.QueryRow("SELECT token FROM github").Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return token, err
}

// SaveGitHubToken replaces the token. Nil removes it.
func (t *Tx) SaveGitHubToken(token []byte) error {
	if token == nil {
		return t.exec(nil, "DELETE FROM github")
	}
	return t.exec(nil, "INSERT INTO github (id, token) VALUES (1, ?) ON CONFLICT DO UPDATE SET token = excluded.token", token)
}

// SendsCommitStatuses reports whether an admin turned the statuses on.
func (t *Tx) SendsCommitStatuses() (enabled bool, err error) {
	err = t.tx.QueryRow("SELECT commit_statuses FROM github").Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

// SetCommitStatuses needs a token.
func (t *Tx) SetCommitStatuses(enabled bool) error {
	return t.exec(ErrNotFound, "UPDATE github SET commit_statuses = ?", enabled)
}

// CommitStatus is what GitHub shows for the newest commit of a workload.
type CommitStatus struct {
	WorkloadID  string `json:"-"`
	Repository  string `json:"repository"`
	Commit      string `json:"commit"`
	DeployID    string `json:"deploy_id,omitempty"`
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description"`
}

// CommitStatuses returns the statuses by workload.
func (t *Tx) CommitStatuses() (map[string]CommitStatus, error) {
	rows, err := t.tx.Query("SELECT workload_id, content FROM commit_statuses")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	statuses := map[string]CommitStatus{}
	for rows.Next() {
		var status CommitStatus
		var content string
		if err := rows.Scan(&status.WorkloadID, &content); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &status); err != nil {
			return nil, err
		}
		statuses[status.WorkloadID] = status
	}
	return statuses, rows.Err()
}

// SaveCommitStatus replaces the status of a workload.
func (t *Tx) SaveCommitStatus(status CommitStatus) error {
	content, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT OR REPLACE INTO commit_statuses VALUES (?, ?)", status.WorkloadID, string(content))
}

// ForgetCommitStatus is for a workload that no longer runs a commit.
func (t *Tx) ForgetCommitStatus(workloadID string) error {
	return t.exec(nil, "DELETE FROM commit_statuses WHERE workload_id = ?", workloadID)
}
