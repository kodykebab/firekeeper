// Package store saves the state of the controller.
package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

var (
	// ErrNotFound means that the object does not exist.
	ErrNotFound = errors.New("not found")
	// ErrVersion means that somebody changed the object since the caller read it.
	ErrVersion = errors.New("the state changed since you read it")
	// ErrRequestReused means that one request ID came with two different requests.
	ErrRequestReused = errors.New("this request ID belongs to another request")
	// ErrInvalid means that the request itself is wrong.
	ErrInvalid = errors.New("the request is not valid")
)

// Store is the database of the controller.
type Store struct {
	database *sql.DB
}

// Create makes the database of a new authority.
func Create(path string, authority model.Authority) (*Store, error) {
	database, err := sqlite.Create(path, migrations)
	if err != nil {
		return nil, err
	}
	if _, err := database.Exec("INSERT INTO meta (one, authority_id, epoch) VALUES (1, ?, ?)", authority.ID, authority.Epoch); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return &Store{database}, nil
}

// Open opens an existing database.
func Open(path string) (*Store, error) {
	database, err := sqlite.Open(path, migrations)
	if err != nil {
		return nil, err
	}
	return &Store{database}, nil
}

// Close closes the database.
func (s *Store) Close() error { return sqlite.Close(s.database) }

// Authority returns the authority and its epoch.
func (s *Store) Authority(ctx context.Context) (authority model.Authority, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT authority_id, epoch FROM meta").Scan(&authority.ID, &authority.Epoch)
	return authority, err
}

// Copy writes a complete copy of the database to a new file.
func (s *Store) Copy(ctx context.Context, path string) error {
	_, err := s.database.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// Tx is one transaction. All its reads see one state.
type Tx struct {
	tx    *sql.Tx
	now   time.Time
	actor string
}

// Read runs an operation that changes nothing.
func (s *Store) Read(ctx context.Context, operation func(*Tx) error) error {
	return s.Write(ctx, "", operation)
}

// errUndo ends the transaction of a Try.
var errUndo = errors.New("undo")

// Try runs an operation and undoes all its changes.
func (s *Store) Try(ctx context.Context, operation func(*Tx) error) error {
	err := s.Write(ctx, "", func(tx *Tx) error { return cmp.Or(operation(tx), errUndo) })
	if err == errUndo {
		return nil
	}
	return err
}

// Write runs an operation of the controller itself or of an agent.
func (s *Store) Write(ctx context.Context, actor string, operation func(*Tx) error) error {
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error {
		return operation(&Tx{tx: transaction, now: time.Now(), actor: actor})
	})
}

// Request is one change request of a person.
type Request struct {
	Actor string
	ID    string
	// ActorName is what jobs and events show.
	ActorName string
	// Content is the request in a form that is equal for equal requests.
	Content []byte
}

// Change runs a change request at most once. The operation fills the reply. A repeated request
// gets the saved reply and changes nothing.
func (s *Store) Change(ctx context.Context, request Request, reply any, operation func(*Tx) error) error {
	if request.ID == "" || len(request.ID) > 100 {
		return fmt.Errorf("%w: the request ID is missing or too long", ErrInvalid)
	}
	hash := sha256.Sum256(request.Content)
	return s.Write(ctx, request.Actor, func(tx *Tx) error {
		var savedHash, savedReply []byte
		err := tx.tx.QueryRow("SELECT hash, reply FROM requests WHERE actor = ? AND id = ?", request.Actor, request.ID).Scan(&savedHash, &savedReply)
		if err == nil {
			if !bytes.Equal(savedHash, hash[:]) {
				return ErrRequestReused
			}
			return json.Unmarshal(savedReply, reply)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		tx.actor = request.ActorName
		if err := operation(tx); err != nil {
			return err
		}
		content, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		_, err = tx.tx.Exec("INSERT INTO requests VALUES (?, ?, ?, ?, ?)", request.Actor, request.ID, hash[:], content, milliseconds(tx.now))
		return err
	})
}

// SavedReply returns the reply of an earlier request, or ErrNotFound.
func (t *Tx) SavedReply(id string, reply any) error {
	var content []byte
	err := t.tx.QueryRow("SELECT reply FROM requests WHERE actor = ? AND id = ?", t.actor, id).Scan(&content)
	if err != nil {
		return found(err)
	}
	return json.Unmarshal(content, reply)
}

// exec runs a statement that must change exactly one row.
func (t *Tx) exec(missing error, statement string, values ...any) error {
	result, err := t.tx.Exec(statement, values...)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 1 {
		return err
	}
	return missing
}

func found(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func milliseconds(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

func timeOf(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	return time.UnixMilli(value)
}
