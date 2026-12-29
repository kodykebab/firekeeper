package store

import (
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/model"
)

// JobState is the progress of one change.
type JobState string

const (
	JobWaiting    JobState = "WAITING"
	JobRunning    JobState = "RUNNING"
	JobBlocked    JobState = "BLOCKED"
	JobSucceeded  JobState = "SUCCEEDED"
	JobFailed     JobState = "FAILED"
	JobSuperseded JobState = "SUPERSEDED"
)

// Finished reports whether the state is final.
func (s JobState) Finished() bool {
	return s == JobSucceeded || s == JobFailed || s == JobSuperseded
}

// Job tracks one generation of one workload until the agent confirms it.
type Job struct {
	Sequence   uint64
	ID         string
	WorkloadID string
	Stack      string
	Workload   string
	Generation uint64
	Kind       string
	State      JobState
	Reason     string
	Detail     string
	Actor      string
	CreatedAt  time.Time
	FinishedAt time.Time
}

func (t *Tx) createJob(intent model.Intent, kind string) (string, error) {
	if err := t.supersedeJobs(intent.WorkloadID); err != nil {
		return "", err
	}
	id := uuid.NewString()
	_, err := t.tx.Exec(`INSERT INTO jobs (id, workload_id, stack, workload, generation, kind, state, actor, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, intent.WorkloadID, intent.Stack, intent.Name, intent.Generation, kind, JobWaiting, t.actor, milliseconds(t.now))
	return id, err
}

func (t *Tx) supersedeJobs(workloadID string) error {
	_, err := t.tx.Exec("UPDATE jobs SET state = ?, finished_at = ? WHERE workload_id = ? AND finished_at = 0",
		JobSuperseded, milliseconds(t.now), workloadID)
	return err
}

const selectJob = `SELECT sequence, id, workload_id, stack, workload, generation, kind, state, reason, detail, actor, created_at, finished_at FROM jobs `

// JobFilter selects jobs. Empty fields select everything.
type JobFilter struct {
	ID         string
	WorkloadID string
	Unfinished bool
	Before     uint64
	Limit      int
}

// ChangedAt returns when the present generation of a workload was saved. It is zero when that was too long ago.
func (t *Tx) ChangedAt(intent model.Intent) (time.Time, error) {
	var created int64
	err := t.tx.QueryRow("SELECT coalesce(min(created_at), 0) FROM jobs WHERE workload_id = ? AND generation = ?", intent.WorkloadID, intent.Generation).Scan(&created)
	return timeOf(created), err
}

// Jobs returns the newest jobs first.
func (t *Tx) Jobs(filter JobFilter) ([]Job, error) {
	// Only the needed conditions are in the statement, because SQLite then uses an index.
	conditions, values := "sequence > 0", []any{}
	if filter.ID != "" {
		conditions, values = conditions+" AND id = ?", append(values, filter.ID)
	}
	if filter.WorkloadID != "" {
		conditions, values = conditions+" AND workload_id = ?", append(values, filter.WorkloadID)
	}
	if filter.Unfinished {
		conditions += " AND finished_at = 0"
	}
	if filter.Before > 0 {
		conditions, values = conditions+" AND sequence < ?", append(values, filter.Before)
	}
	rows, err := t.tx.Query(selectJob+"WHERE "+conditions+" ORDER BY sequence DESC LIMIT ?", append(values, limit(filter.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		var createdAt, finishedAt int64
		if err := rows.Scan(&job.Sequence, &job.ID, &job.WorkloadID, &job.Stack, &job.Workload, &job.Generation, &job.Kind,
			&job.State, &job.Reason, &job.Detail, &job.Actor, &createdAt, &finishedAt); err != nil {
			return nil, err
		}
		job.CreatedAt, job.FinishedAt = timeOf(createdAt), timeOf(finishedAt)
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// SetJobState saves the progress of a job that is not finished.
func (t *Tx) SetJobState(id string, state JobState, reason, detail string) error {
	finishedAt := int64(0)
	if state.Finished() {
		finishedAt = milliseconds(t.now)
	}
	return t.exec(ErrNotFound, "UPDATE jobs SET state = ?, reason = ?, detail = ?, finished_at = ? WHERE id = ? AND finished_at = 0",
		state, reason, detail, finishedAt, id)
}

// Severity says how important an event is.
type Severity string

const (
	SeverityInfo    Severity = "INFO"
	SeverityWarning Severity = "WARNING"
	SeverityError   Severity = "ERROR"
)

// Event is one entry of the activity log.
type Event struct {
	ID       uint64
	Time     time.Time
	Severity Severity
	Kind     string
	Message  string
	Actor    string
	Node     string
	Stack    string
	Workload string
}

// AddEvent adds an entry. The message must not contain a secret.
func (t *Tx) AddEvent(event Event) error {
	if event.Severity == "" {
		event.Severity = SeverityInfo
	}
	_, err := t.tx.Exec(`INSERT INTO events (time, severity, kind, message, actor, node, stack, workload) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		milliseconds(t.now), event.Severity, event.Kind, event.Message, t.actor, event.Node, event.Stack, event.Workload)
	return err
}

// EventFilter selects events. Empty fields select everything.
type EventFilter struct {
	Node, Stack, Workload string
	// Before returns older events, and After newer ones.
	Before, After uint64
	Limit         int
	// OldestFirst turns the order around. The newest event is first without it.
	OldestFirst bool
}

// Events returns the selected events.
func (t *Tx) Events(filter EventFilter) ([]Event, error) {
	order := "DESC"
	if filter.OldestFirst {
		order = "ASC"
	}
	rows, err := t.tx.Query(`SELECT id, time, severity, kind, message, actor, node, stack, workload FROM events
		WHERE ? IN ('', node) AND ? IN ('', stack) AND ? IN ('', workload) AND (? = 0 OR id < ?) AND id > ?
		ORDER BY id `+order+` LIMIT ?`,
		filter.Node, filter.Stack, filter.Workload, filter.Before, filter.Before, filter.After, limit(filter.Limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var event Event
		var at int64
		if err := rows.Scan(&event.ID, &at, &event.Severity, &event.Kind, &event.Message, &event.Actor, &event.Node, &event.Stack, &event.Workload); err != nil {
			return nil, err
		}
		event.Time = timeOf(at)
		events = append(events, event)
	}
	return events, rows.Err()
}

// LastEvent returns the ID of the newest event, or zero.
func (t *Tx) LastEvent() (id uint64, err error) {
	err = t.tx.QueryRow("SELECT COALESCE(max(id), 0) FROM events").Scan(&id)
	return id, err
}

func limit(requested int) int {
	if requested <= 0 {
		return 100
	}
	return min(requested, 1000)
}

const (
	historyAge  = 30 * 24 * time.Hour
	requestAge  = 90 * 24 * time.Hour
	messageAge  = 24 * time.Hour
	historyRows = 50_000
)

// Trim deletes old history. It never deletes an unfinished job, or the last news about the sleep of a node.
func (t *Tx) Trim() error {
	oldest := milliseconds(t.now.Add(-historyAge))
	for _, step := range []struct {
		statement string
		values    []any
	}{
		{"DELETE FROM backup_requests WHERE finished_at BETWEEN 1 AND ?", []any{oldest}},
		{"DELETE FROM messages WHERE created_at < ?", []any{milliseconds(t.now.Add(-messageAge))}},
		{`DELETE FROM events WHERE (time < ? OR id <= (SELECT max(id) FROM events) - ?)
			AND id NOT IN (SELECT max(id) FROM events WHERE kind IN ` + sleepKinds + ` GROUP BY node)`, []any{oldest, historyRows}},
		{"DELETE FROM jobs WHERE finished_at > 0 AND (finished_at < ? OR sequence <= (SELECT max(sequence) FROM jobs) - ?)", []any{oldest, historyRows}},
		{"DELETE FROM requests WHERE created_at < ?", []any{milliseconds(t.now.Add(-requestAge))}},
		{"DELETE FROM invites WHERE expires_at < ?", []any{oldest}},
	} {
		if _, err := t.tx.Exec(step.statement, step.values...); err != nil {
			return err
		}
	}
	return nil
}
