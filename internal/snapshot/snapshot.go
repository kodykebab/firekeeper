// Package snapshot keeps the newest encrypted controller snapshots in a directory.
package snapshot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaximumBytes limits one encrypted snapshot.
const MaximumBytes = 256 << 20

const suffix = ".age"

// Directory holds snapshots. The name of each file is its time in milliseconds.
type Directory struct {
	Path string
	Keep int
}

// Newest returns the time of the newest snapshot, or zero without one.
func (d Directory) Newest() (time.Time, error) {
	times, err := d.times()
	if err != nil || len(times) == 0 {
		return time.Time{}, err
	}
	return time.UnixMilli(times[len(times)-1]), nil
}

// Open opens the snapshot of a time.
func (d Directory) Open(at time.Time) (*os.File, error) { return os.Open(d.file(at.UnixMilli())) }

// Save writes a complete snapshot or nothing. Then it deletes the oldest ones.
func (d Directory) Save(at time.Time, content io.Reader) error {
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return err
	}
	// The name is fixed, so a crash leaves at most one partial file.
	partial := filepath.Join(d.Path, "partial")
	file, err := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(partial)
	size, err := io.Copy(file, io.LimitReader(content, MaximumBytes+1))
	if err == nil && size > MaximumBytes {
		err = fmt.Errorf("the snapshot is larger than %d MiB", MaximumBytes>>20)
	}
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(partial, d.file(at.UnixMilli())); err != nil {
		return err
	}
	times, err := d.times()
	for _, old := range times[:max(0, len(times)-d.Keep)] {
		err = errors.Join(err, os.Remove(d.file(old)))
	}
	return err
}

func (d Directory) file(milliseconds int64) string {
	return filepath.Join(d.Path, strconv.FormatInt(milliseconds, 10)+suffix)
}

func (d Directory) times() ([]int64, error) {
	entries, err := os.ReadDir(d.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var times []int64
	for _, entry := range entries {
		name, isSnapshot := strings.CutSuffix(entry.Name(), suffix)
		if milliseconds, err := strconv.ParseInt(name, 10, 64); isSnapshot && err == nil {
			times = append(times, milliseconds)
		}
	}
	slices.Sort(times)
	return times, err
}
