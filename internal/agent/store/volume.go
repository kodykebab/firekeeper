package store

import (
	"context"
	"database/sql"
	"errors"
)

// Volume is what the agent knows about the directory of a managed volume.
type Volume struct {
	// Preview is the stack of the preview that the agent made the directory for, or empty.
	Preview string
	// Ended means that the preview is gone, and that the agent deletes the directory.
	Ended bool
}

// Volume returns what the agent knows about a directory. Known is false when it never existed.
func (s *Store) Volume(ctx context.Context, directory string) (volume Volume, known bool, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT preview, ended FROM volumes WHERE directory = ?", directory).Scan(&volume.Preview, &volume.Ended)
	if errors.Is(err, sql.ErrNoRows) {
		return volume, false, nil
	}
	return volume, err == nil, err
}

// SaveVolume remembers the directory of a managed volume. A directory that is known already stays as it is.
func (s *Store) SaveVolume(ctx context.Context, directory, preview string) error {
	_, err := s.database.ExecContext(ctx, "INSERT INTO volumes VALUES (?, ?, 0) ON CONFLICT DO NOTHING", directory, preview)
	return err
}

// ManagedDirectories lists known non-preview locations, including those left by removed stacks.
func (s *Store) ManagedDirectories(ctx context.Context, limit int) (directories []string, err error) {
	rows, err := s.database.QueryContext(ctx, "SELECT directory FROM volumes WHERE preview = '' AND ended = 0 ORDER BY directory LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var directory string
		if err := rows.Scan(&directory); err != nil {
			return nil, err
		}
		directories = append(directories, directory)
	}
	return directories, rows.Err()
}

// EndedVolumes returns the directories of previews that are gone.
func (s *Store) EndedVolumes(ctx context.Context) (directories []string, err error) {
	rows, err := s.database.QueryContext(ctx, "SELECT directory FROM volumes WHERE ended = 1 AND preview != '' ORDER BY directory")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var directory string
		if err := rows.Scan(&directory); err != nil {
			return nil, err
		}
		directories = append(directories, directory)
	}
	return directories, rows.Err()
}

// ForgetVolume forgets the directory of a preview after its deletion.
func (s *Store) ForgetVolume(ctx context.Context, directory string) error {
	_, err := s.database.ExecContext(ctx, "DELETE FROM volumes WHERE directory = ? AND ended = 1", directory)
	return err
}
