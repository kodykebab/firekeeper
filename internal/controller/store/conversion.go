package store

import (
	"encoding/json"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// ConversionStep is what the conversion of a stack waits for.
type ConversionStep string

const (
	ConversionPrepare ConversionStep = "PREPARE" // the node learns which containers use the volumes
	ConversionBackup  ConversionStep = "BACKUP"  // while the old containers still run
	ConversionStop    ConversionStep = "STOP"    // the old containers
	ConversionStart   ConversionStep = "START"   // the new containers
	ConversionReturn  ConversionStep = "RETURN"  // the node deletes the new containers
	ConversionSuccess ConversionStep = "SUCCESS"
	ConversionFailure ConversionStep = "FAILURE"
	ConversionUndone  ConversionStep = "UNDONE"
)

// Conversion is the last time that containers of Firekeeper took the place of the existing ones of a stack.
type Conversion struct {
	Stack string `json:"stack"`
	// Old and New are the same workloads before and after. Their generations mean nothing.
	Old []model.Intent `json:"old"`
	New []model.Intent `json:"new"`
	// The volumes and the backups belong to the whole stack.
	OldVolumes []model.Volume      `json:"old_volumes,omitempty"`
	Volumes    []model.Volume      `json:"volumes,omitempty"`
	Backup     *model.BackupPolicy `json:"backup,omitempty"`
	Step       ConversionStep      `json:"step"`
	RequestID  string              `json:"request_id,omitempty"`
	Error      string              `json:"error,omitempty"`
	ChangedAt  time.Time           `json:"changed_at"`
}

// Finished reports whether the conversion has a result.
func (c Conversion) Finished() bool {
	return c.Step == ConversionSuccess || c.Step == ConversionFailure || c.Step == ConversionUndone
}

// Conversions returns the last conversion of each stack that had one.
func (t *Tx) Conversions() ([]Conversion, error) {
	rows, err := t.tx.Query("SELECT content FROM conversions ORDER BY stack")
	if err != nil {
		return nil, err
	}
	contents, err := collect(rows, func(content *string) []any { return []any{content} })
	var conversions []Conversion
	for _, content := range contents {
		var conversion Conversion
		if err := json.Unmarshal([]byte(content), &conversion); err != nil {
			return nil, err
		}
		conversions = append(conversions, conversion)
	}
	return conversions, err
}

// Conversion returns the last conversion of a stack, or ErrNotFound.
func (t *Tx) Conversion(stack string) (conversion Conversion, err error) {
	var content string
	if err := t.tx.QueryRow("SELECT content FROM conversions WHERE stack = ?", stack).Scan(&content); err != nil {
		return Conversion{}, found(err)
	}
	return conversion, json.Unmarshal([]byte(content), &conversion)
}

// SaveConversion replaces the last conversion of the stack.
func (t *Tx) SaveConversion(conversion Conversion) error {
	conversion.ChangedAt = t.now
	content, err := json.Marshal(conversion)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT INTO conversions VALUES (?, ?) ON CONFLICT (stack) DO UPDATE SET content = excluded.content", conversion.Stack, string(content))
}
