package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kodykebab/firekeeper/internal/observe"
)

const maximumDirectories = 128

// Only the inventory loop owns these readings. After a restart it samples again.
type directoryScan struct {
	last      time.Time
	next      int
	readings  []observe.DirectoryUsage
	truncated bool
}

func (a *Agent) measureDirectories(ctx context.Context, inventory *observe.Inventory) {
	scan := &a.directoryScan
	if time.Since(scan.last) >= time.Minute {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		dirs, err := a.store.ManagedDirectories(ctx, maximumDirectories+1)
		if err != nil {
			a.log.Warn("cannot list managed directories", "error", err)
			return
		}
		scan.truncated = len(dirs) > maximumDirectories
		scan.sample(ctx, dirs[:min(len(dirs), maximumDirectories)])
	}
	inventory.Directories = scan.readings
	inventory.TruncatedDirectories = scan.truncated
}

func (s *directoryScan) sample(ctx context.Context, dirs []string) {
	s.last = time.Now()
	previous := map[string]observe.DirectoryUsage{}
	for _, d := range s.readings {
		previous[d.Directory] = d
	}
	// A session can still be sending the last inventory.
	s.readings = make([]observe.DirectoryUsage, len(dirs))
	for i, dir := range dirs {
		d := previous[dir]
		if time.Now().Round(0).Sub(d.At.Round(0)) > 15*time.Minute {
			d = observe.DirectoryUsage{Directory: dir}
		}
		s.readings[i] = d
	}
	for i := 0; i < min(len(dirs), 16) && ctx.Err() == nil; i++ {
		index := s.next % len(dirs)
		s.next = index + 1
		d := &s.readings[index]
		limit, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		size, err := allocatedBytes(limit, d.Directory)
		cancel()
		d.At, d.Bytes = time.Now(), nil
		if err == nil {
			d.Bytes = &size
		}
	}
}

var errScanLimit = errors.New("directory scan exceeded its limit")

// Use directory descriptors so a rename cannot redirect the scan through a symlink.
func allocatedBytes(ctx context.Context, directory string) (int64, error) {
	stack := filepath.Dir(directory)
	parent, err := unix.Open(stack, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(parent)
	var total int64
	entries := 0
	seen := map[uint64]bool{}
	var rootDevice uint64
	var walk func(int, string, int) error
	walk = func(parent int, name string, depth int) error {
		if depth > 64 {
			return errScanLimit
		}
		fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		dir := os.NewFile(uintptr(fd), name)
		defer dir.Close()
		var info unix.Stat_t
		if err := unix.Fstat(fd, &info); err != nil {
			return err
		}
		if depth == 0 {
			rootDevice = uint64(info.Dev)
		}
		if uint64(info.Dev) != rootDevice {
			return errScanLimit
		}
		total += info.Blocks * 512
		for {
			names, err := dir.Readdirnames(128)
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			for _, child := range names {
				entries++
				if entries > 50000 || ctx.Err() != nil {
					return errScanLimit
				}
				if err := unix.Fstatat(fd, child, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
					return err
				}
				if uint64(info.Dev) != rootDevice {
					return errScanLimit
				}
				if info.Mode&unix.S_IFMT == unix.S_IFDIR {
					if err := walk(fd, child, depth+1); err != nil {
						return err
					}
					continue
				}
				if info.Nlink > 1 {
					if seen[info.Ino] {
						continue
					}
					seen[info.Ino] = true
				}
				total += info.Blocks * 512
			}
		}
	}
	if err := walk(parent, filepath.Base(directory), 0); err != nil {
		return 0, err
	}
	return total, nil
}
