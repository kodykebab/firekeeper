// Package volume checks that a directory is on the filesystem that the manifest names.
package volume

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	mountTable      = "/proc/self/mountinfo"
	filesystemLinks = "/dev/disk/by-uuid"
)

// Problem returns why a workload must not start with this volume, or "". It writes nothing.
func Problem(volume model.Volume) string {
	information, err := os.Stat(volume.Directory)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "the directory " + volume.Directory + " does not exist"
	case err != nil:
		return err.Error()
	case !information.IsDir():
		return volume.Directory + " is not a directory"
	}
	found, err := mountOf(volume.Directory)
	if err != nil {
		return err.Error()
	}
	if found.readOnly {
		return "the filesystem of " + volume.Directory + " is read-only"
	}
	uuid, err := found.uuid()
	if err != nil {
		return err.Error()
	}
	if uuid != strings.ToLower(volume.FilesystemUUID) {
		return fmt.Sprintf("%s is on the filesystem %s, and the manifest names %s", volume.Directory, uuid, volume.FilesystemUUID)
	}
	return ""
}

// Create makes a directory, if it is missing, and returns the UUID of its filesystem.
func Create(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", errors.New("the directory needs an absolute path")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	return Filesystem(directory)
}

// Filesystem returns the UUID of the filesystem of a directory.
func Filesystem(directory string) (string, error) {
	found, err := mountOf(directory)
	if err != nil {
		return "", err
	}
	return found.uuid()
}

// OnRootFilesystem reports whether a file is on the filesystem that the host starts from.
func OnRootFilesystem(path string) (bool, error) {
	root, err := mountOf("/")
	if err != nil {
		return false, err
	}
	found, err := mountOf(path)
	return found.source == root.source, err
}

type mount struct {
	point    string
	source   string
	readOnly bool
}

func mountOf(directory string) (mount, error) {
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return mount{}, err
	}
	table, err := os.ReadFile(mountTable)
	if err != nil {
		return mount{}, err
	}
	return find(string(table), resolved)
}

// find returns the mount with the longest matching path. A later mount hides an earlier one.
func find(table, path string) (mount, error) {
	var best mount
	for line := range strings.Lines(table) {
		// The format is in proc_pid_mountinfo(5). Optional fields end at the separator "-".
		left, right, found := strings.Cut(line, " - ")
		fields, source := strings.Fields(left), strings.Fields(right)
		if !found || len(fields) < 6 || len(source) < 3 {
			continue
		}
		point := unescape(fields[4])
		if path != point && !strings.HasPrefix(path, strings.TrimSuffix(point, "/")+"/") || len(point) < len(best.point) {
			continue
		}
		options := append(strings.Split(fields[5], ","), strings.Split(source[2], ",")...)
		best = mount{point: point, source: unescape(source[1]), readOnly: slices.Contains(options, "ro")}
	}
	if best.point == "" {
		return mount{}, errors.New("no filesystem is mounted at " + path)
	}
	return best, nil
}

// unescape decodes the characters that the kernel writes in octal.
func unescape(text string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(text)
}

func (m mount) uuid() (string, error) {
	device, err := filepath.EvalSymlinks(m.source)
	if err != nil || !strings.HasPrefix(device, "/dev/") {
		return "", fmt.Errorf("the filesystem at %s (%s) has no disk with a UUID", m.point, m.source)
	}
	links, err := os.ReadDir(filesystemLinks)
	if err != nil {
		return "", err
	}
	for _, link := range links {
		if target, err := filepath.EvalSymlinks(filepath.Join(filesystemLinks, link.Name())); err == nil && target == device {
			return strings.ToLower(link.Name()), nil
		}
	}
	return "", fmt.Errorf("the filesystem at %s (%s) has no UUID", m.point, device)
}
