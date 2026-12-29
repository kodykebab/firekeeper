// Package sqlite opens the databases of the controller and the agent.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite" // registers the driver
)

// ErrNewerSchema means that a newer program wrote the database.
var ErrNewerSchema = errors.New("the database belongs to a newer version of the program")

// Open opens an existing database, checks its settings and applies the missing migrations.
// Migration n of the list brings the schema to version n+1.
func Open(path string, migrations []string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return open(path, migrations, durable)
}

// Create makes a new database. It fails if the file exists.
func Create(path string, migrations []string) (*sql.DB, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return open(path, migrations, durable)
}

// OpenRelaxed opens or creates a database that may lose its last changes when the power fails.
func OpenRelaxed(path string, migrations []string) (*sql.DB, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return open(path, migrations, relaxed)
}

// Values of the setting `synchronous`.
const (
	relaxed = "1" // NORMAL
	durable = "2" // FULL
)

func open(path string, migrations []string, synchronous string) (*sql.DB, error) {
	options := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(2000)", "journal_mode(WAL)", "synchronous(" + synchronous + ")", "foreign_keys(1)",
	}}
	database, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: url.PathEscape(path), RawQuery: options.Encode()}).String())
	if err != nil {
		return nil, err
	}
	// One connection makes this process the one writer and gives every read the last write.
	database.SetMaxOpenConns(1)
	if err := prepare(database, migrations, synchronous); err != nil {
		return nil, errors.Join(fmt.Errorf("database %s: %w", path, err), database.Close())
	}
	return database, nil
}

func prepare(database *sql.DB, migrations []string, synchronous string) error {
	for _, setting := range []struct{ name, want string }{
		{"journal_mode", "wal"}, {"synchronous", synchronous}, {"foreign_keys", "1"},
	} {
		var got string
		if err := database.QueryRow("PRAGMA " + setting.name).Scan(&got); err != nil {
			return err
		}
		if got != setting.want {
			return fmt.Errorf("%s is %s, not %s", setting.name, got, setting.want)
		}
	}
	var version int
	if err := database.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return ErrNewerSchema
	}
	for ; version < len(migrations); version++ {
		err := Transaction(context.Background(), database, func(transaction *sql.Tx) error {
			if _, err := transaction.Exec(migrations[version]); err != nil {
				return err
			}
			_, err := transaction.Exec(fmt.Sprintf("PRAGMA user_version = %d", version+1))
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
	}
	return nil
}

// closeTimeout is long for a transaction, and short for the end of a program.
const closeTimeout = 10 * time.Second

// Close waits for the open transaction and closes the database. DB.Close alone returns while a transaction still holds the file.
func Close(database *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	last, err := database.Conn(ctx) // the only connection
	if err != nil {
		return errors.Join(fmt.Errorf("wait for the last transaction: %w", err), database.Close())
	}
	return errors.Join(database.Close(), last.Close())
}

// Transaction runs the operation in one transaction. An error rolls everything back.
func Transaction(ctx context.Context, database *sql.DB, operation func(*sql.Tx) error) error {
	transaction, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	err = operation(transaction)
	switch {
	case errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil:
		return ctx.Err() // the end of the context rolled the transaction back
	case err != nil:
		return err
	}
	return transaction.Commit()
}
