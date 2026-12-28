package store

import (
	"encoding/json"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// MoveStep is what the move of a stack waits for.
type MoveStep string

const (
	MoveBackup     MoveStep = "BACKUP"      // the first one, while the apps still run
	MoveStop       MoveStep = "STOP"        // the old node deletes the containers
	MoveLastBackup MoveStep = "LAST_BACKUP" // the changes since the first one
	MoveRestore    MoveStep = "RESTORE"     // on the new node
	MoveStart      MoveStep = "START"       // on the new node
	MoveReturn     MoveStep = "RETURN"      // the new node deletes the containers, because they do not work
	MoveSuccess    MoveStep = "SUCCESS"
	MoveFailure    MoveStep = "FAILURE"
)

// Move is the last move of a stack to another node.
type Move struct {
	Stack string `json:"stack"`
	// From and To are the IDs of the nodes. The stack belongs to From until its data is on To.
	From string `json:"from"`
	To   string `json:"to"`
	// OldVolumes and Volumes are the places on the two nodes.
	OldVolumes []model.Volume `json:"old_volumes,omitempty"`
	Volumes    []model.Volume `json:"volumes,omitempty"`
	// Workloads and Manifest are from before the move.
	Workloads []model.Intent `json:"workloads"`
	Manifest  string         `json:"manifest"`
	Step      MoveStep       `json:"step"`
	// RequestID is the backup or the restore that the step waits for.
	RequestID string    `json:"request_id,omitempty"`
	Error     string    `json:"error,omitempty"`
	ChangedAt time.Time `json:"changed_at"`
}

// Finished reports whether the move has a result.
func (m Move) Finished() bool { return m.Step == MoveSuccess || m.Step == MoveFailure }

// Moves returns the last move of each stack that moved.
func (t *Tx) Moves() ([]Move, error) {
	rows, err := t.tx.Query("SELECT content FROM moves ORDER BY stack")
	if err != nil {
		return nil, err
	}
	contents, err := collect(rows, func(content *string) []any { return []any{content} })
	var moves []Move
	for _, content := range contents {
		var move Move
		if err := json.Unmarshal([]byte(content), &move); err != nil {
			return nil, err
		}
		moves = append(moves, move)
	}
	return moves, err
}

// Move returns the last move of a stack, or ErrNotFound.
func (t *Tx) Move(stack string) (move Move, err error) {
	var content string
	if err := t.tx.QueryRow("SELECT content FROM moves WHERE stack = ?", stack).Scan(&content); err != nil {
		return Move{}, found(err)
	}
	return move, json.Unmarshal([]byte(content), &move)
}

// SaveMove replaces the last move of the stack.
func (t *Tx) SaveMove(move Move) error {
	move.ChangedAt = t.now
	content, err := json.Marshal(move)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT INTO moves VALUES (?, ?) ON CONFLICT (stack) DO UPDATE SET content = excluded.content", move.Stack, string(content))
}
