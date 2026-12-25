package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

// Accept saves the complete intent of the node, or nothing.
//
// Agreement about history also ends the recovery hold. It returns ErrConflict when the message would move a workload back in history. The caller
// then sets a recovery hold.
func (s *Store) Accept(ctx context.Context, intent model.NodeIntent) error {
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error {
		if err := acceptAuthority(transaction, intent.Authority); err != nil {
			return err
		}
		received := map[string]bool{}
		for _, workload := range intent.Workloads {
			if received[workload.WorkloadID] {
				return fmt.Errorf("workload %s appears twice", workload.WorkloadID)
			}
			received[workload.WorkloadID] = true
			if err := acceptWorkload(transaction, workload); err != nil {
				return err
			}
		}
		if err := forgetRemoved(transaction, received); err != nil {
			return err
		}
		if _, err := transaction.Exec("DELETE FROM holds WHERE reason = ?", model.ReasonRecoveryHold); err != nil {
			return err
		}
		return replaceSecrets(transaction, intent.Secrets)
	})
}

// AcceptAuthority saves the epoch of the controller before any intent arrives. With hold it also
// starts the recovery hold.
func (s *Store) AcceptAuthority(ctx context.Context, authority model.Authority, hold bool) error {
	return sqlite.Transaction(ctx, s.database, func(transaction *sql.Tx) error {
		if err := acceptAuthority(transaction, authority); err != nil || !hold {
			return err
		}
		return setHold(transaction, model.ReasonRecoveryHold, "the restored controller and this node disagree about history")
	})
}

func acceptAuthority(transaction *sql.Tx, received model.Authority) error {
	var saved model.Authority
	if err := transaction.QueryRow("SELECT id, epoch FROM authority").Scan(&saved.ID, &saved.Epoch); err != nil {
		return err
	}
	if received.ID != saved.ID {
		return fmt.Errorf("the intent comes from another authority: %s", received.ID)
	}
	if received.Epoch < saved.Epoch {
		return ErrOldEpoch
	}
	_, err := transaction.Exec("UPDATE authority SET epoch = ?", received.Epoch)
	return err
}

func acceptWorkload(transaction *sql.Tx, received model.EncodedIntent) error {
	if _, err := received.Decode(); err != nil {
		return err
	}
	var generation uint64
	var hash string
	err := transaction.QueryRow("SELECT generation, hash FROM intents WHERE workload_id = ?", received.WorkloadID).Scan(&generation, &hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case received.Generation < generation:
		return fmt.Errorf("%w: workload %s has generation %d here and %d there", ErrConflict, received.WorkloadID, generation, received.Generation)
	case received.Generation == generation && received.Hash != hash:
		return fmt.Errorf("%w: generation %d of workload %s has two contents", ErrConflict, generation, received.WorkloadID)
	case received.Generation == generation:
		return nil
	}
	_, err = transaction.Exec(`
		INSERT INTO intents (workload_id, generation, hash, content) VALUES (?, ?, ?, ?)
		ON CONFLICT (workload_id) DO UPDATE SET generation = excluded.generation, hash = excluded.hash, content = excluded.content, finished = 0`,
		received.WorkloadID, received.Generation, received.Hash, received.Content)
	return err
}

// forgetRemoved deletes finished removals that the controller no longer lists. Any other
// missing workload is a conflict, because absence never means removal.
func forgetRemoved(transaction *sql.Tx, received map[string]bool) error {
	rows, err := transaction.Query("SELECT workload_id, finished FROM intents")
	if err != nil {
		return err
	}
	defer rows.Close()
	var finished []string
	for rows.Next() {
		var id string
		var isFinished bool
		if err := rows.Scan(&id, &isFinished); err != nil {
			return err
		}
		if received[id] {
			continue
		}
		if !isFinished {
			return fmt.Errorf("%w: the controller does not know workload %s", ErrConflict, id)
		}
		finished = append(finished, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range finished {
		if _, err := transaction.Exec("DELETE FROM intents WHERE workload_id = ?", id); err != nil {
			return err
		}
	}
	return nil
}

func replaceSecrets(transaction *sql.Tx, secrets []model.Secret) error {
	if _, err := transaction.Exec("DELETE FROM secrets"); err != nil {
		return err
	}
	for _, secret := range secrets {
		if _, err := transaction.Exec("INSERT INTO secrets VALUES (?, ?, ?)", secret.Name, secret.Version, secret.Value); err != nil {
			return err
		}
	}
	return nil
}
