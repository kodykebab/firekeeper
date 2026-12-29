package store

import "github.com/kodykebab/firekeeper/internal/model"

// An old copy is a workload that a lost node may still run after its stack got another node. Its intent is the removal.

// KeepOldCopies notes that the node of a stack must delete the containers of the stack when it is back. The stack then
// goes to another node.
func (t *Tx) KeepOldCopies(stack string) error {
	return t.exec(nil, `INSERT INTO old_copies SELECT node_id, id, generation, hash, content
		FROM workloads JOIN stacks ON stacks.name = stack WHERE stack = ?`, stack)
}

// SaveOldCopy notes that a node must delete one workload that belongs to another node now.
func (t *Tx) SaveOldCopy(nodeID string, removal model.EncodedIntent) error {
	return t.exec(nil, "INSERT OR REPLACE INTO old_copies VALUES (?, ?, ?, ?, ?)", nodeID, removal.WorkloadID, removal.Generation, removal.Hash, removal.Content)
}

// OldCopies returns the removals that a node has not confirmed.
func (t *Tx) OldCopies(nodeID string) ([]Workload, error) {
	return t.workloads("SELECT node_id, workload_id, generation, hash, content, '{}', 0 FROM old_copies WHERE node_id = ? ORDER BY workload_id", nodeID)
}

// OldNodes returns the names of the nodes that may still run an old copy, by the ID of the workload.
func (t *Tx) OldNodes() (map[string][]string, error) {
	rows, err := t.tx.Query("SELECT workload_id, nodes.name FROM old_copies JOIN nodes ON nodes.id = node_id ORDER BY nodes.name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string][]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = append(names[id], name)
	}
	return names, rows.Err()
}

// ForgetOldCopy deletes the note after the node confirmed this generation of the removal.
func (t *Tx) ForgetOldCopy(nodeID, workloadID string, generation uint64) error {
	return t.exec(nil, "DELETE FROM old_copies WHERE node_id = ? AND workload_id = ? AND generation = ?", nodeID, workloadID, generation)
}
