package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ImageCheck records the last lookup for one installed image and platform.
type ImageCheck struct {
	Current, Architecture, Candidate, Releases, Problem string
	Major                                               bool
	CheckedAt                                           time.Time
}

// ImageCheck never reuses an offer after a move to a different platform or a change of image.
func (t *Tx) ImageCheck(id, current, architecture string) (ImageCheck, error) {
	var content string
	err := t.tx.QueryRow("SELECT content FROM image_checks WHERE workload=?", id).Scan(&content)
	var check ImageCheck
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return check, err
	}
	if err == nil {
		if err := json.Unmarshal([]byte(content), &check); err != nil {
			return check, err
		}
	}
	if check.Current != current || check.Architecture != architecture {
		check = ImageCheck{Current: current, Architecture: architecture}
	}
	return check, nil
}

// SaveImageCheck replaces the previous result, including a candidate no longer available.
func (t *Tx) SaveImageCheck(id string, check ImageCheck) error {
	content, err := json.Marshal(check)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT INTO image_checks VALUES (?,?) ON CONFLICT(workload) DO UPDATE SET content=excluded.content", id, string(content))
}
