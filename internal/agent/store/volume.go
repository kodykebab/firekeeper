package store

import "context"

// HasVolume reports whether the directory of a managed volume existed before.
func (s *Store) HasVolume(ctx context.Context, directory string) (known bool, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM volumes WHERE directory = ?)", directory).Scan(&known)
	return known, err
}

// SaveVolume remembers the directory of a managed volume for good.
func (s *Store) SaveVolume(ctx context.Context, directory string) error {
	_, err := s.database.ExecContext(ctx, "INSERT INTO volumes VALUES (?) ON CONFLICT DO NOTHING", directory)
	return err
}
