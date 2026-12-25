package store

import (
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Secret is one encrypted secret.
type Secret struct {
	Name      string
	Version   uint64
	Encrypted []byte
	UpdatedAt time.Time
}

// SaveSecret saves a new version and returns its number.
func (t *Tx) SaveSecret(name string, encrypted []byte) (version uint64, err error) {
	err = t.tx.QueryRow(`INSERT INTO secrets VALUES (?, 1, ?, ?) ON CONFLICT (name) DO UPDATE
		SET version = version + 1, value = excluded.value, updated_at = excluded.updated_at RETURNING version`,
		name, encrypted, milliseconds(t.now)).Scan(&version)
	return version, err
}

// Secrets returns all secrets by name.
func (t *Tx) Secrets() ([]Secret, error) {
	rows, err := t.tx.Query("SELECT name, version, value, updated_at FROM secrets ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var secrets []Secret
	for rows.Next() {
		var secret Secret
		var updatedAt int64
		if err := rows.Scan(&secret.Name, &secret.Version, &secret.Encrypted, &updatedAt); err != nil {
			return nil, err
		}
		secret.UpdatedAt = timeOf(updatedAt)
		secrets = append(secrets, secret)
	}
	return secrets, rows.Err()
}

// RemoveSecret deletes a secret that no workload uses.
func (t *Tx) RemoveSecret(name string) error {
	workloads, err := t.Workloads("")
	if err != nil {
		return err
	}
	for _, workload := range workloads {
		if workload.Intent.Desired != model.DesiredRemoved && workload.Intent.UsesSecret(name) {
			return fmt.Errorf("%w: %s/%s uses the secret", ErrInvalid, workload.Intent.Stack, workload.Intent.Name)
		}
	}
	return t.exec(ErrNotFound, "DELETE FROM secrets WHERE name = ?", name)
}
