package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var migrations = []string{
	"CREATE TABLE first (id INTEGER PRIMARY KEY) STRICT",
	"CREATE TABLE second (id INTEGER PRIMARY KEY) STRICT",
}

func TestMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a b?.db")
	database, err := Create(path, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("INSERT INTO first VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	database.Close()

	database, err = Open(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	var id int
	if err := database.QueryRow("SELECT id FROM first").Scan(&id); err != nil || id != 7 {
		t.Fatalf("old data: id=%d err=%v", id, err)
	}
	if _, err := database.Exec("INSERT INTO second VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	database.Close()

	if _, err := Open(path, migrations[:1]); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("an old program opened a newer database: %v", err)
	}
	if _, err := Create(path, migrations); err == nil {
		t.Fatal("Create replaced an existing database")
	}
	if mode, _ := os.Stat(path); mode.Mode().Perm() != 0o600 {
		t.Fatalf("mode is %s", mode.Mode())
	}
}

func TestOpenNeedsAnExistingFile(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "none.db"), migrations); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
}

func TestFailedMigrationChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	database, err := Create(path, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
	if _, err := Open(path, []string{migrations[0], "CREATE TABLE half (id INTEGER) STRICT; broken"}); err == nil {
		t.Fatal("the broken migration passed")
	}
	database, err = Open(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var count int
	if err := database.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'half'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("half a migration stayed: count=%d err=%v", count, err)
	}
	err = Transaction(context.Background(), database, func(transaction *sql.Tx) error {
		transaction.Exec("INSERT INTO first VALUES (1)")
		return errors.New("stop")
	})
	if err == nil {
		t.Fatal("the error was lost")
	}
	if err := database.QueryRow("SELECT count(*) FROM first").Scan(&count); err != nil || count != 0 {
		t.Fatalf("the rollback left %d rows, err=%v", count, err)
	}
}

// TestEndedContext shows the end of the context, not the state of the transaction that it rolled back.
func TestEndedContext(t *testing.T) {
	database, err := Create(filepath.Join(t.TempDir(), "test.db"), []string{"CREATE TABLE numbers (value INTEGER) STRICT;"})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx, cancel := context.WithCancel(t.Context())
	err = Transaction(ctx, database, func(transaction *sql.Tx) error {
		cancel()
		for {
			if _, err := transaction.Exec("INSERT INTO numbers VALUES (1)"); err != nil {
				return err
			}
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
}

// TestCloseWaits closes the database during a transaction, as the end of a program does.
func TestCloseWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	database, err := Create(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	started, ended := make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- Transaction(context.Background(), database, func(transaction *sql.Tx) error {
			close(started)
			time.Sleep(200 * time.Millisecond)
			_, err := transaction.Exec("INSERT INTO first VALUES (7)")
			return err
		})
	}()
	<-started
	if err := Close(database); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", path) // it does not wait for a lock
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec("DELETE FROM first WHERE id = 7"); err != nil {
		t.Errorf("the closed database still holds the file: %v", err)
	}
	if err := <-ended; err != nil {
		t.Errorf("the transaction ended with %v", err)
	}
}
