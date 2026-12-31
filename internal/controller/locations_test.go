package controller

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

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
