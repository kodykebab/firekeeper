package volume

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

const table = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw
30 22 8:17 / /srv rw,relatime shared:2 master:1 - ext4 /dev/sdb1 rw
31 30 8:33 / /srv/my\040data ro,relatime - btrfs /dev/sdc1 rw,subvol=/a
32 22 8:49 / /srv rw,relatime - xfs /dev/sdd1 ro
33 22 0:40 / /srvother rw - tmpfs tmpfs rw
`

func TestFind(t *testing.T) {
	for path, want := range map[string]mount{
		"/home":           {"/", "/dev/sda2", false},
		"/srv":            {"/srv", "/dev/sdd1", true},
		"/srv/db":         {"/srv", "/dev/sdd1", true},
		"/srv/my data/db": {"/srv/my data", "/dev/sdc1", true},
		"/srvother/db":    {"/srvother", "tmpfs", false},
		"/srvotherwise":   {"/", "/dev/sda2", false},
	} {
		if got, err := find(table, path); err != nil || got != want {
			t.Errorf("%s: got %+v, %v", path, got, err)
		}
	}
}

// TestMissingDisk covers acceptance test A09 on a real filesystem. It needs root on a test host.
func TestMissingDisk(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_MOUNT") == "" {
		t.Skip("FIREKEEPER_TEST_MOUNT is not set")
	}
	run := func(name string, arguments ...string) string {
		t.Helper()
		output, err := exec.Command(name, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, arguments, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	directory := t.TempDir()
	point := filepath.Join(directory, "disk")
	if err := os.Mkdir(point, 0o755); err != nil {
		t.Fatal(err)
	}
	attach := func(name string) {
		t.Helper()
		image := filepath.Join(directory, name)
		if _, err := os.Stat(image); err != nil {
			run("truncate", "-s", "16M", image)
			run("mkfs.ext4", "-q", image)
		}
		run("mount", "-o", "loop", image, point)
		run("udevadm", "settle")
	}
	detach := func() { run("umount", point) }

	attach("first")
	uuid, err := Create(filepath.Join(point, "data"))
	if err != nil {
		t.Fatal(err)
	}
	data := model.Volume{Name: "data", Directory: filepath.Join(point, "data"), FilesystemUUID: strings.ToUpper(uuid)}
	if problem := Problem(data); problem != "" {
		t.Errorf("a good volume: %s", problem)
	}
	run("mount", "-o", "remount,ro", point)
	if problem := Problem(data); !strings.Contains(problem, "read-only") {
		t.Errorf("a read-only disk: %q", problem)
	}
	detach()
	if problem := Problem(data); !strings.Contains(problem, "does not exist") {
		t.Errorf("an unmounted disk: %q", problem)
	}
	attach("second")
	if err := os.Mkdir(data.Directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if problem := Problem(data); !strings.Contains(problem, "is on the filesystem") {
		t.Errorf("another disk: %q", problem)
	}
	detach()
	if left, err := os.ReadDir(point); err != nil || len(left) > 0 {
		t.Errorf("something was written below the mount point: %v, %v", left, err)
	}
}
