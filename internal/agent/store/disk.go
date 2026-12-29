package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Disk is the disk of a VM that the agent created. It outlives the VM.
type Disk struct {
	WorkloadID string
	Image      string
	// SHA256 is the checksum of the image, or "" until the disk is complete.
	SHA256 string
	// Base is the name of the image that the disk needs, or "" for a disk that holds everything itself.
	Base string
}

// Disk returns the disk with the name.
func (s *Store) Disk(ctx context.Context, name string) (disk Disk, found bool, err error) {
	err = s.database.QueryRowContext(ctx, "SELECT workload_id, image, sha256, base FROM disks WHERE name = ?", name).Scan(&disk.WorkloadID, &disk.Image, &disk.SHA256, &disk.Base)
	if errors.Is(err, sql.ErrNoRows) {
		return disk, false, nil
	}
	return disk, err == nil, err
}

// SaveDisk saves the disk with the name.
func (s *Store) SaveDisk(ctx context.Context, name string, disk Disk) error {
	_, err := s.database.ExecContext(ctx, `INSERT INTO disks VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET workload_id = excluded.workload_id, image = excluded.image, sha256 = excluded.sha256, base = excluded.base`,
		name, disk.WorkloadID, disk.Image, disk.SHA256, disk.Base)
	return err
}

// CompleteDisk notes that the disk is ready for the VM of the workload.
func (s *Store) CompleteDisk(ctx context.Context, name, workloadID, sha256 string) error {
	_, err := s.database.ExecContext(ctx, "UPDATE disks SET workload_id = ?, sha256 = ? WHERE name = ?", workloadID, sha256, name)
	return err
}

// Base is an image that disks share.
type Base struct {
	Name string
	// SHA256 is empty until the image is complete.
	SHA256 string
	// Disks are the names of the disks that the agent made from it. Some can be gone.
	Disks []string
}

// Bases returns all images that disks share.
func (s *Store) Bases(ctx context.Context) (bases []Base, err error) {
	rows, err := s.database.QueryContext(ctx, `SELECT bases.name, bases.sha256, COALESCE(json_group_array(disks.name) FILTER (WHERE disks.name IS NOT NULL), '[]')
		FROM bases LEFT JOIN disks ON disks.base = bases.name GROUP BY bases.name ORDER BY bases.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var base Base
		var disks string
		if err := rows.Scan(&base.Name, &base.SHA256, &disks); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(disks), &base.Disks); err != nil {
			return nil, err
		}
		bases = append(bases, base)
	}
	return bases, rows.Err()
}

// SaveBase saves an image. The checksum is empty before the download.
func (s *Store) SaveBase(ctx context.Context, name, sha256 string) error {
	_, err := s.database.ExecContext(ctx, "INSERT INTO bases VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET sha256 = excluded.sha256", name, sha256)
	return err
}

// ForgetBase forgets an image that no disk needs.
func (s *Store) ForgetBase(ctx context.Context, name string) error {
	_, err := s.database.ExecContext(ctx, "DELETE FROM bases WHERE name = ?", name)
	return err
}
