package store

import "database/sql"

// ShellsAllowed reports whether an admin turned shells on.
func (t *Tx) ShellsAllowed() (bool, error) {
	var allowed sql.NullBool
	err := t.tx.QueryRow("SELECT shells_allowed FROM meta").Scan(&allowed)
	return allowed.Bool, err
}

// AllowShells saves the choice of an admin.
func (t *Tx) AllowShells(allowed bool) error {
	return t.exec(nil, "UPDATE meta SET shells_allowed = ?", allowed)
}

// AllowShellsAsBefore takes over the setting of an old controller.yaml, unless an admin already chose.
func (t *Tx) AllowShellsAsBefore() error {
	return t.exec(nil, "UPDATE meta SET shells_allowed = 1 WHERE shells_allowed IS NULL")
}
