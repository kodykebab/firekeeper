package controller

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestCopyCapacity(t *testing.T) {
	now := time.Now()
	loc := model.StorageLocation{Directory: "/data/root", Mount: "/data"}
	usage := nodeUsage{}
	root := &pb.MountedFilesystem{Directory: "/", FreeBytes: 60e9, TotalBytes: 100e9}
	disk := &pb.MountedFilesystem{Directory: "/data", FreeBytes: 13e9, TotalBytes: 100e9}
	mounts := []*pb.MountedFilesystem{root, disk}
	if usage.canCopy(loc, mounts[:1], 0, 1e9, now) || !usage.canCopy(loc, mounts, 2e9, 1e9, now) {
		t.Fatal("a new host needs a reading for the destination mount")
	}
	usage.disks = map[string][]freeSpace{"/data": {{at: now, free: 40e9, total: 100e9}}}
	if usage.canCopy(loc, mounts, 2e9, 1e9+1, now) {
		t.Fatal("older history masked the reserve for an earlier copy")
	}
	disk.TotalBytes = 200e9
	if usage.canCopy(loc, mounts, 0, 1e9, now) {
		t.Fatal("ignored the ten percent reserve")
	}
	disk.TotalBytes, disk.ReadOnly = 100e9, true
	if usage.canCopy(loc, mounts, 0, 1e9, now) {
		t.Fatal("older history masked a read-only disk")
	}
	if !usage.canCopy(loc, nil, 0, 1e9, now) || usage.canCopy(loc, nil, 0, 1e9, now.Add(3*time.Hour)) {
		t.Fatal("only recent hourly data can stand in for missing inventory")
	}
}

func TestStorageMove(t *testing.T) {
	node := store.Node{ID: "n", Information: store.NodeInformation{VolumeDirectory: "/volumes", VolumeFilesystem: "system", Locations: map[string]model.StorageLocation{"vault": {Directory: "/data/root", Mount: "/data", Filesystem: "other", Class: "archival"}}}}
	stack := store.Stack{Name: "photos", Backup: &model.BackupPolicy{Target: "remote"}, Volumes: []model.Volume{{Name: "pictures", Managed: true}}, Placement: model.Placement{Location: "vault"}}
	destinations, err := newPlaces(stack, node)
	if err != nil || destinations[0].Directory != "/data/root/photos/pictures" || destinations[0].FilesystemUUID != "other" {
		t.Fatal(destinations, err)
	}
	c := &Controller{}
	c.usage.readAt = map[string]time.Time{"n": time.Now()}
	c.usage.nodes = map[string]nodeUsage{"n": {disks: map[string][]freeSpace{"/": samplesOf(400, 0), "/data": samplesOf(1, 0)}}}
	if problem, err := c.diskProblem(t.Context(), node, stack.Placement); err != nil || problem == "" {
		t.Fatal("checked the wrong disk", err)
	}
	node.Information.Locations = nil
	if _, err := newPlaces(stack, node); err == nil {
		t.Fatal("used the default without the required location")
	}
}
