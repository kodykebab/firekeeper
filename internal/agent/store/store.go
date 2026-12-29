// Package store saves the state of the agent.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/planner"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

var migrations = []string{`
CREATE TABLE authority (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	id TEXT NOT NULL,
	epoch INTEGER NOT NULL
) STRICT;
CREATE TABLE intents (
	workload_id TEXT PRIMARY KEY,
	generation INTEGER NOT NULL,
	hash TEXT NOT NULL,
	content BLOB NOT NULL,
	finished INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE records (
	workload_id TEXT PRIMARY KEY REFERENCES intents ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	record TEXT NOT NULL
) STRICT;
CREATE TABLE images (
	workload_id TEXT PRIMARY KEY REFERENCES intents ON DELETE CASCADE,
	reference TEXT NOT NULL,
	pull INTEGER NOT NULL,
	digest TEXT NOT NULL,
	missing INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE secrets (
	name TEXT PRIMARY KEY,
	version INTEGER NOT NULL,
	value BLOB NOT NULL
) STRICT;
CREATE TABLE holds (
	reason TEXT PRIMARY KEY,
	detail TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE leases (
	workload_id TEXT PRIMARY KEY REFERENCES intents ON DELETE CASCADE,
	id TEXT NOT NULL,
	ends_at INTEGER NOT NULL
) STRICT;
`, `
CREATE TABLE image_registry (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	content TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE routing (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	content TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE backup_plan (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	content TEXT NOT NULL
) STRICT;
CREATE TABLE backup_statuses (
	path TEXT PRIMARY KEY,
	content TEXT NOT NULL
) STRICT;
CREATE TABLE backup_requests (
	id TEXT PRIMARY KEY,
	content TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE volumes (
	directory TEXT PRIMARY KEY
) STRICT;
`, `
CREATE TABLE disks (
	name TEXT PRIMARY KEY,
	workload_id TEXT NOT NULL UNIQUE,
	image TEXT NOT NULL,
	sha256 TEXT NOT NULL
) STRICT;
`, `
-- preview is the stack of the preview that the agent made the directory for. Only such a volume can be deleted.
ALTER TABLE volumes ADD COLUMN preview TEXT NOT NULL DEFAULT '';
ALTER TABLE volumes ADD COLUMN ended INTEGER NOT NULL DEFAULT 0;
`, `
-- base is the image that the disk needs. An older disk holds everything itself.
ALTER TABLE disks ADD COLUMN base TEXT NOT NULL DEFAULT '';
CREATE TABLE bases (
	name TEXT PRIMARY KEY,
	sha256 TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE calls (
	workload_id TEXT NOT NULL REFERENCES intents ON DELETE CASCADE,
	path TEXT NOT NULL,
	schedule TEXT NOT NULL,
	record TEXT NOT NULL,
	PRIMARY KEY (workload_id, path, schedule)
) STRICT;
`}

// ErrConflict means that the controller and the agent disagree about history.
var ErrConflict = errors.New("the intent conflicts with the history of this node")

// ErrOldEpoch means that the message comes from a controller that a restore replaced.
var ErrOldEpoch = errors.New("the controller has an old epoch")

// Store is the database of the agent.
type Store struct {
	database *sql.DB
}

// Create makes the database of a new node.
func Create(path string, authority model.Authority) (*Store, error) {
	database, err := sqlite.Create(path, migrations)
	if err != nil {
		return nil, err
	}
	if _, err := database.Exec("INSERT INTO authority VALUES (1, ?, ?)", authority.ID, authority.Epoch); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return &Store{database}, nil
}

// Open opens the database of an enrolled node.
func Open(path string) (*Store, error) {
	database, err := sqlite.Open(path, migrations)
	if err != nil {
		return nil, err
	}
	return &Store{database}, nil
}

// Close closes the database.
func (s *Store) Close() error { return sqlite.Close(s.database) }

// Authority returns the accepted authority.
func (s *Store) Authority(ctx context.Context) (authority model.Authority, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT id, epoch FROM authority").Scan(&authority.ID, &authority.Epoch)
	return authority, err
}

// Workload is one saved intent with the work that the agent did for it.
type Workload struct {
	Intent model.Intent
	Record planner.Record
	Digest string // the resolved image, or "" when it must be pulled. A new VM has its complete disk instead.
	// ImageMissing means that the host lost the image. A pull of the digest brings it back.
	ImageMissing bool
	Finished     bool // a removal that is complete
	// LeaseID names the last request to keep the workload awake until AwakeUntil.
	LeaseID    string
	AwakeUntil time.Time
}

// Workloads returns every saved workload.
func (s *Store) Workloads(ctx context.Context) ([]Workload, error) {
	rows, err := s.database.QueryContext(ctx, `
		SELECT intents.workload_id, intents.generation, hash, content, finished,
			COALESCE(records.generation, 0), COALESCE(record, '{}'),
			COALESCE(reference, ''), COALESCE(pull, 0), COALESCE(digest, ''), COALESCE(missing, 0),
			COALESCE(leases.id, ''), COALESCE(ends_at, 0), COALESCE(image, ''), COALESCE(sha256, '')
		FROM intents LEFT JOIN records USING (workload_id) LEFT JOIN images USING (workload_id) LEFT JOIN leases USING (workload_id) LEFT JOIN disks USING (workload_id)
		ORDER BY intents.workload_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var workloads []Workload
	for rows.Next() {
		var encoded model.EncodedIntent
		var workload Workload
		var recordGeneration, pull uint64
		var record, reference, digest, diskImage, diskDigest string
		var leaseEnd int64
		if err := rows.Scan(&encoded.WorkloadID, &encoded.Generation, &encoded.Hash, &encoded.Content, &workload.Finished,
			&recordGeneration, &record, &reference, &pull, &digest, &workload.ImageMissing, &workload.LeaseID, &leaseEnd, &diskImage, &diskDigest); err != nil {
			return nil, err
		}
		if workload.Intent, err = encoded.Decode(); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(record), &workload.Record); err != nil {
			return nil, fmt.Errorf("record of %s: %w", encoded.WorkloadID, err)
		}
		if recordGeneration != workload.Intent.InstanceGeneration() {
			workload.Record = workload.Record.ForNewGeneration()
		}
		if container := workload.Intent.Container; container != nil && container.Image == reference && container.Pull == pull {
			workload.Digest = digest
		}
		if workload.Intent.CreatesVM() && workload.Intent.VM.New.Image == diskImage {
			workload.Digest = diskDigest
		}
		workload.AwakeUntil = time.Unix(leaseEnd, 0)
		workloads = append(workloads, workload)
	}
	return workloads, rows.Err()
}

// Intents returns every saved intent in its original encoding.
func (s *Store) Intents(ctx context.Context) ([]model.EncodedIntent, error) {
	rows, err := s.database.QueryContext(ctx, "SELECT workload_id, generation, hash, content FROM intents ORDER BY workload_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var intents []model.EncodedIntent
	for rows.Next() {
		var intent model.EncodedIntent
		if err := rows.Scan(&intent.WorkloadID, &intent.Generation, &intent.Hash, &intent.Content); err != nil {
			return nil, err
		}
		intents = append(intents, intent)
	}
	return intents, rows.Err()
}

// SaveRecord saves the record of the generation, unless a newer generation arrived.
func (s *Store) SaveRecord(ctx context.Context, intent model.Intent, record planner.Record) error {
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	// The result of an operation must not get lost when the generation changed during the call.
	_, err = s.database.ExecContext(ctx, `
		INSERT INTO records VALUES (?, ?, ?)
		ON CONFLICT (workload_id) DO UPDATE SET generation = excluded.generation, record = excluded.record`,
		intent.WorkloadID, intent.InstanceGeneration(), string(content))
	return err
}

// SaveDigest saves the image that a pull resolved.
func (s *Store) SaveDigest(ctx context.Context, intent model.Intent, digest string) error {
	_, err := s.database.ExecContext(ctx, `
		INSERT INTO images VALUES (?, ?, ?, ?, 0)
		ON CONFLICT (workload_id) DO UPDATE SET reference = excluded.reference, pull = excluded.pull, digest = excluded.digest, missing = 0`,
		intent.WorkloadID, intent.Container.Image, intent.Container.Pull, digest)
	return err
}

// ForgetImage notes that the host no longer has the image. The digest stays.
func (s *Store) ForgetImage(ctx context.Context, intent model.Intent) error {
	_, err := s.database.ExecContext(ctx, "UPDATE images SET missing = 1 WHERE workload_id = ?", intent.WorkloadID)
	return err
}

// Finish marks a removal as complete, if the intent did not change since. The last removal of a preview also ends its
// volumes, so a later stack with the same name never gets one that is about to go.
func (s *Store) Finish(ctx context.Context, intent model.Intent) error {
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error {
		if _, err := transaction.Exec("UPDATE intents SET finished = 1 WHERE workload_id = ? AND generation = ?", intent.WorkloadID, intent.Generation); err != nil {
			return err
		}
		_, err := transaction.Exec(`UPDATE volumes SET ended = 1 WHERE preview = ? AND NOT EXISTS
			(SELECT 1 FROM intents WHERE finished = 0 AND json_extract(CAST(content AS TEXT), '$.stack') = preview)`, intent.Stack)
		return err
	})
}

// SetLease keeps a workload awake until the time, and replaces its last lease.
func (s *Store) SetLease(ctx context.Context, workloadID, id string, until time.Time) error {
	_, err := s.database.ExecContext(ctx, `INSERT INTO leases VALUES (?, ?, ?)
		ON CONFLICT (workload_id) DO UPDATE SET id = excluded.id, ends_at = excluded.ends_at`, workloadID, id, until.Unix())
	return err
}

// SaveImageRegistry replaces where the images are, so a pull also works without the controller.
func (s *Store) SaveImageRegistry(ctx context.Context, registry model.ImageRegistry) error {
	content, err := json.Marshal(registry)
	if err != nil {
		return err
	}
	_, err = s.database.ExecContext(ctx, `INSERT INTO image_registry VALUES (1, ?)
		ON CONFLICT (one) DO UPDATE SET content = excluded.content`, string(content))
	return err
}

// ImageRegistry returns where the images are. It is empty when no node keeps them.
func (s *Store) ImageRegistry(ctx context.Context) (registry model.ImageRegistry, err error) {
	var content string
	err = s.database.QueryRowContext(ctx, "SELECT content FROM image_registry").Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return registry, nil
	}
	if err != nil {
		return registry, err
	}
	return registry, json.Unmarshal([]byte(content), &registry)
}

// SaveRouting replaces the routes, so the router also works without the controller.
func (s *Store) SaveRouting(ctx context.Context, routing model.Routing) error {
	content, err := json.Marshal(routing)
	if err != nil {
		return err
	}
	_, err = s.database.ExecContext(ctx, `INSERT INTO routing VALUES (1, ?)
		ON CONFLICT (one) DO UPDATE SET content = excluded.content`, string(content))
	return err
}

// Routing returns the saved routes. It is empty when no node runs the router.
func (s *Store) Routing(ctx context.Context) (routing model.Routing, err error) {
	var content string
	err = s.database.QueryRowContext(ctx, "SELECT content FROM routing").Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return routing, nil
	}
	if err != nil {
		return routing, err
	}
	return routing, json.Unmarshal([]byte(content), &routing)
}

// Secrets returns the saved secrets by name.
func (s *Store) Secrets(ctx context.Context) (map[string]model.Secret, error) {
	rows, err := s.database.QueryContext(ctx, "SELECT name, version, value FROM secrets")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	secrets := map[string]model.Secret{}
	for rows.Next() {
		var secret model.Secret
		if err := rows.Scan(&secret.Name, &secret.Version, &secret.Value); err != nil {
			return nil, err
		}
		secrets[secret.Name] = secret
	}
	return secrets, rows.Err()
}

// SetHold activates a hold.
func (s *Store) SetHold(ctx context.Context, reason model.Reason, detail string) error {
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error { return setHold(transaction, reason, detail) })
}

func setHold(transaction *sql.Tx, reason model.Reason, detail string) error {
	_, err := transaction.Exec(`INSERT INTO holds VALUES (?, ?)
		ON CONFLICT (reason) DO UPDATE SET detail = excluded.detail`, reason, detail)
	return err
}

// ClearHold ends a hold.
func (s *Store) ClearHold(ctx context.Context, reason model.Reason) error {
	_, err := s.database.ExecContext(ctx, "DELETE FROM holds WHERE reason = ?", reason)
	return err
}

// Holds returns the active holds with their details.
func (s *Store) Holds(ctx context.Context) (map[model.Reason]string, error) {
	rows, err := s.database.QueryContext(ctx, "SELECT reason, detail FROM holds")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	holds := map[model.Reason]string{}
	for rows.Next() {
		var reason model.Reason
		var detail string
		if err := rows.Scan(&reason, &detail); err != nil {
			return nil, err
		}
		holds[reason] = detail
	}
	return holds, rows.Err()
}
