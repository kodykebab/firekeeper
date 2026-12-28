package store

import "time"

// Catalog is a list of apps that somebody else keeps.
type Catalog struct {
	Name string
	URL  string
	// Content is what the last good download had.
	Content string
	TriedAt time.Time
	// Problem says why the last download failed.
	Problem string
}

// Catalogs returns all catalogs that a user added.
func (t *Tx) Catalogs() ([]Catalog, error) {
	rows, err := t.tx.Query("SELECT name, url, content, tried_at, problem FROM catalogs ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var catalogs []Catalog
	for rows.Next() {
		var catalog Catalog
		var triedAt int64
		if err := rows.Scan(&catalog.Name, &catalog.URL, &catalog.Content, &triedAt, &catalog.Problem); err != nil {
			return nil, err
		}
		catalog.TriedAt = timeOf(triedAt)
		catalogs = append(catalogs, catalog)
	}
	return catalogs, rows.Err()
}

// SaveCatalog adds or replaces a catalog that was downloaded now.
func (t *Tx) SaveCatalog(name, url, content string) error {
	return t.exec(nil, `INSERT INTO catalogs (name, url, content, tried_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET url = excluded.url, content = excluded.content, tried_at = excluded.tried_at, problem = ''`,
		name, url, content, milliseconds(t.now))
}

// SaveCatalogProblem keeps the older content of a catalog.
func (t *Tx) SaveCatalogProblem(name, problem string) error {
	return t.exec(ErrNotFound, "UPDATE catalogs SET problem = ?, tried_at = ? WHERE name = ?", problem, milliseconds(t.now), name)
}

// RemoveCatalog forgets a catalog.
func (t *Tx) RemoveCatalog(name string) error {
	return t.exec(ErrNotFound, "DELETE FROM catalogs WHERE name = ?", name)
}
