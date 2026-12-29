package store

// SavingSuggestions reports whether suggestions count the average use of memory instead of the highest one.
func (t *Tx) SavingSuggestions() (saving bool, err error) {
	err = t.tx.QueryRow("SELECT saving_suggestions FROM meta").Scan(&saving)
	return saving, err
}

// SaveSuggestions saves the choice of an admin.
func (t *Tx) SaveSuggestions(saving bool) error {
	return t.exec(nil, "UPDATE meta SET saving_suggestions = ?", saving)
}
