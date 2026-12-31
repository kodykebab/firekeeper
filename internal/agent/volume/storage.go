package volume

import (
	"os"
	"path/filepath"
	"strings"
)

// Storage reports the mount and a placement hint, without guessing a class for virtual layers.
func Storage(directory string) (mountPoint, class string) {
	m, err := mountOf(directory)
	if err != nil {
		return "", ""
	}
	device, err := filepath.EvalSymlinks(m.source)
	if err != nil || !strings.HasPrefix(device, "/dev/") {
		return m.point, ""
	}
	block, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", filepath.Base(device)))
	if err != nil {
		return m.point, ""
	}
	if _, err := os.Stat(filepath.Join(block, "partition")); err == nil {
		block = filepath.Dir(block)
	}
	if _, err := os.Stat(filepath.Join(block, "device")); err != nil {
		return m.point, ""
	}
	rotation, _ := os.ReadFile(filepath.Join(block, "queue/rotational"))
	switch strings.TrimSpace(string(rotation)) {
	case "0":
		return m.point, "fast"
	case "1":
		return m.point, "general"
	}
	return m.point, ""
}
