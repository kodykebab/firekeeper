package store

import (
	"fmt"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Authority returns the authority and its epoch.
func (t *Tx) Authority() (authority model.Authority, err error) {
	err = t.tx.QueryRow("SELECT authority_id, epoch FROM meta").Scan(&authority.ID, &authority.Epoch)
	return authority, err
}

// RaiseEpoch starts the epoch of a restored controller. The clock makes it higher than the epoch
// of another restore from the same snapshot.
func (t *Tx) RaiseEpoch() error {
	_, err := t.tx.Exec("UPDATE meta SET epoch = max(epoch + 1, ?)", t.now.Unix())
	return err
}

// AgreeWithNode notes that the controller and the agent agree about history in this epoch.
func (t *Tx) AgreeWithNode(id string) error {
	return t.exec(ErrNotFound, "UPDATE nodes SET epoch = (SELECT epoch FROM meta) WHERE id = ?", id)
}

// AdoptIntent saves an intent at its own generation, whatever the controller knew before.
func (t *Tx) AdoptIntent(nodeID string, encoded model.EncodedIntent) error {
	intent, err := encoded.Decode()
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(`INSERT INTO stacks (name, node_id, revision) VALUES (?, ?, 1) ON CONFLICT (name) DO UPDATE SET revision = revision + 1`, intent.Stack, nodeID)
	if err != nil {
		return err
	}
	var other int
	err = t.tx.QueryRow(`SELECT (SELECT count(*) FROM stacks WHERE name = ? AND node_id != ?) +
		(SELECT count(*) FROM workloads WHERE stack = ? AND name = ? AND id != ?)`,
		intent.Stack, nodeID, intent.Stack, intent.Name, intent.WorkloadID).Scan(&other)
	if err != nil {
		return err
	}
	if other > 0 {
		return fmt.Errorf("%w: another workload has the name %s/%s", ErrInvalid, intent.Stack, intent.Name)
	}
	for _, volume := range intent.Volumes {
		_, err := t.tx.Exec(`INSERT INTO volumes VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (stack, name) DO UPDATE
			SET directory = excluded.directory, filesystem_uuid = excluded.filesystem_uuid, managed = excluded.managed, existing = excluded.existing, preview = excluded.preview`,
			intent.Stack, volume.Name, volume.Directory, volume.FilesystemUUID, volume.Managed, volume.Existing, volume.Preview)
		if err != nil {
			return err
		}
	}
	_, err = t.tx.Exec(`INSERT INTO workloads VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO UPDATE
		SET generation = excluded.generation, hash = excluded.hash, content = excluded.content`,
		intent.WorkloadID, intent.Stack, intent.Name, encoded.Generation, encoded.Hash, encoded.Content)
	if err != nil {
		return err
	}
	_, err = t.createJob(intent, "recover")
	return err
}

// ForgetWorkload deletes a workload that the agent does not have.
func (t *Tx) ForgetWorkload(intent model.Intent) error {
	if err := t.supersedeJobs(intent.WorkloadID); err != nil {
		return err
	}
	return t.deleteWorkload(intent)
}

// RaiseSecretVersion makes the version higher than one that a container already uses.
func (t *Tx) RaiseSecretVersion(name string, used uint64) error {
	_, err := t.tx.Exec("UPDATE secrets SET version = ? WHERE name = ? AND version <= ?", used+1, name, used)
	return err
}
