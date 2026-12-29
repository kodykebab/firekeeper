package store

import "encoding/json"

// Preview is a copy of a stack for a pull request.
type Preview struct {
	Stack      string `json:"-"`
	Parent     string `json:"-"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	Repository string `json:"repository"`
	// Revision is the one of the parent that the preview copies. It is zero until the first copy is saved.
	Revision uint64 `json:"revision,omitempty"`
	// Closed means that Firekeeper stopped the preview while its pull request was still open.
	Closed bool `json:"closed,omitempty"`
	// Problem says why the preview is not up to date.
	Problem string `json:"problem,omitempty"`
}

// Previews returns all previews, the newest pull request first.
func (t *Tx) Previews() ([]Preview, error) {
	rows, err := t.tx.Query("SELECT stack, parent, content FROM previews ORDER BY parent, content ->> 'number' DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var previews []Preview
	for rows.Next() {
		var preview Preview
		var content string
		if err := rows.Scan(&preview.Stack, &preview.Parent, &content); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &preview); err != nil {
			return nil, err
		}
		previews = append(previews, preview)
	}
	return previews, rows.Err()
}

// SavePreview adds or replaces a preview.
func (t *Tx) SavePreview(preview Preview) error {
	content, err := json.Marshal(preview)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT OR REPLACE INTO previews VALUES (?, ?, ?)", preview.Stack, preview.Parent, string(content))
}

// ForgetPreview deletes the record. The stack stays.
func (t *Tx) ForgetPreview(stack string) error {
	return t.exec(nil, "DELETE FROM previews WHERE stack = ?", stack)
}
