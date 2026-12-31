package store

// SavingSuggestions reports whether suggestions count the average use of memory instead of the highest one.
func (t *Tx) SavingSuggestions() (saving bool, margin int32, err error) {
	err = t.tx.QueryRow("SELECT saving_suggestions,margin_percent FROM meta").Scan(&saving, &margin)
	return saving, margin, err
}

// SaveSuggestions saves the choice of an admin.
func (t *Tx) SaveSuggestions(saving bool, margin *int32) error {
	return t.exec(nil, "UPDATE meta SET saving_suggestions = ?,margin_percent = COALESCE(?,margin_percent)", saving, margin)
}
