package store

import (
	"encoding/json"
	"time"
)

// PullTest is the last attempt for one pull request, with its own log and no image.
type PullTest struct {
	Deploy
	Configuration string    `json:"configuration"`
	RetryAt       time.Time `json:"retry_at,omitzero"`
}

// PullTests returns the latest attempt of each pull request, newest number first.
func (t *Tx) PullTests(workloadID string) ([]PullTest, error) {
	rows, err := t.tx.Query("SELECT id, created_at, content FROM pull_tests WHERE workload_id = ? ORDER BY number DESC", workloadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tests []PullTest
	for rows.Next() {
		var test PullTest
		var created int64
		var content string
		if err := rows.Scan(&test.ID, &created, &content); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &test); err != nil {
			return nil, err
		}
		test.WorkloadID, test.At = workloadID, timeOf(created)
		tests = append(tests, test)
	}
	return tests, rows.Err()
}

// StartPullTest replaces the previous head of the pull request.
func (t *Tx) StartPullTest(test PullTest) error {
	content, err := json.Marshal(test)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT OR REPLACE INTO pull_tests (workload_id, number, id, created_at, content) VALUES (?, ?, ?, ?, ?)", test.WorkloadID, test.Source.PullRequest, test.ID, milliseconds(t.now), string(content))
}

// EndPullTest saves the result only while this attempt still owns the row.
func (t *Tx) EndPullTest(test PullTest, log []byte) error {
	test.EndedAt = t.now
	content, err := json.Marshal(test)
	if err != nil {
		return err
	}
	compressed, err := compressLog(log)
	if err != nil {
		return err
	}
	return t.exec(nil, "UPDATE pull_tests SET content = ?, log = ? WHERE id = ? AND content ->> 'stopped' IS NULL", string(content), compressed, test.ID)
}

// ForgetPullTest drops the result and log when the pull request goes away.
func (t *Tx) ForgetPullTest(id string) error {
	return t.exec(nil, "DELETE FROM pull_tests WHERE id = ?", id)
}
