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
	return t.exec(nil, "INSERT OR REPLACE INTO github VALUES (1, ?)", token)
}
