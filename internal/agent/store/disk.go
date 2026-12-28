package store

import (
	"context"
	"database/sql"
	"errors"
)

// Disk is the disk of a VM that the agent created. It outlives the VM.
type Disk struct {
	WorkloadID string
	Image      string
	// SHA256 is the checksum of the image, or "" until the disk is complete.
	SHA256 string
}

// Disk returns the disk with the name.
func (s *Store) Disk(ctx context.Context, name string) (disk Disk, found bool, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT workload_id, image, sha256 FROM disks WHERE name = ?", name).Scan(&disk.WorkloadID, &disk.Image, &disk.SHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return disk, false, nil
	}
	return disk, err == nil, err
}

// SaveDisk saves the disk with the name.
func (s *Store) SaveDisk(ctx context.Context, name string, disk Disk) error {
	_, err := s.database.ExecContext(ctx, `INSERT INTO disks VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET workload_id = excluded.workload_id, image = excluded.image, sha256 = excluded.sha256`,
		name, disk.WorkloadID, disk.Image, disk.SHA256)
	return err
}
