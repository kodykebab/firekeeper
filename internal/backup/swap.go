package backup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// The names of the directories in a volume show how far a swap came. The new content waits in newPrefix. As soon as
// all old entries are in beforePrefix, it gets the name readyPrefix and moves up.
const (
	newPrefix    = ownPrefix + "new-"
	readyPrefix  = ownPrefix + "ready-"
	beforePrefix = ownPrefix + "before-"
	// lostAndFound belongs to the filesystem of a volume that is a mount point.
	lostAndFound = "lost+found"
)

// SwapJob puts the content of a restore in place and keeps the old one. No container may use the volumes.
type SwapJob struct {
	ID      string   `json:"id"`
	Volumes []string `json:"volumes"`
}

// DiscardJob deletes what restores left in the volumes.
type DiscardJob struct {
	Volumes []string `json:"volumes"`
}

func (h *Helper) swap(job SwapJob) error {
	for _, name := range job.Volumes {
		if err := swapVolume(h.volume(name), job.ID); err != nil {
			return err
		}
	}
	return nil
}

// swapVolume continues where an earlier run ended.
func swapVolume(volume, id string) error {
	waiting, ready, before := filepath.Join(volume, newPrefix+id), filepath.Join(volume, readyPrefix+id), filepath.Join(volume, beforePrefix+id)
	switch exists, err := isThere(waiting); {
	case err != nil:
		return err
	case exists:
		if err := os.Mkdir(before, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := moveContent(volume, before); err != nil {
			return err
		}
		if err := os.Rename(waiting, ready); err != nil {
			return err
		}
	}
	exists, err := isThere(ready)
	if err != nil {
		return err
	}
	if !exists {
		// Only a complete run leaves the old content without the new one next to it.
		if complete, err := isThere(before); err != nil || complete {
			return err
		}
		return errors.New("the volume does not have the content from the backup any more")
	}
	if err := moveContent(ready, volume); err != nil {
		return err
	}
	return os.Remove(ready)
}

func (h *Helper) discard(job DiscardJob) error { return h.remove(job.Volumes, newPrefix, beforePrefix) }

// remove deletes the directories of earlier restores whose names start with one of the prefixes.
func (h *Helper) remove(volumes []string, prefixes ...string) error {
	for _, name := range volumes {
		entries, err := os.ReadDir(h.volume(name))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(entry.Name(), prefix) }) {
				continue
			}
			if err := os.RemoveAll(filepath.Join(h.volume(name), entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func isThere(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// moveContent also gives the new place the owner and the mode of the old one.
func moveContent(from, to string) error {
	if err := copyAttributes(from, to); err != nil {
		return err
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !belongsToUser(entry.Name()) {
			continue
		}
		if err := os.Rename(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
			return err
		}
	}
	return syncFilesystem(to)
}

func belongsToUser(name string) bool {
	return !strings.HasPrefix(name, ownPrefix) && name != lostAndFound
}

func copyAttributes(from, to string) error {
	information, err := os.Stat(from)
	if err != nil {
		return err
	}
	if owner, ok := information.Sys().(*syscall.Stat_t); ok {
		if err := os.Chown(to, int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	const special = os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	return os.Chmod(to, information.Mode()&(os.ModePerm|special))
}
