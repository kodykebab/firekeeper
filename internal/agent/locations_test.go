package agent

import (
	"path/filepath"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestStorageLocations(t *testing.T) {
	c := Configuration{Directory: "/state", Volumes: "/volumes", Locations: map[string]model.StorageLocation{"fast": {Directory: "/volumes/sub", Filesystem: "abcd"}}}
	if c.checkLocations() == nil {
		t.Fatal("overlapping locations")
	}
	root := t.TempDir()
	c.Locations["fast"] = model.StorageLocation{Directory: root, Filesystem: "abcd", Class: "fast"}
	if err := c.checkLocations(); err != nil {
		t.Fatal(err)
	}
	v := volumes{root: c.Volumes, locations: c.Locations, check: func(m model.Volume) string {
		if m.Directory != root || m.FilesystemUUID != "abcd" {
			return "wrong disk"
		}
		return ""
	}}
	data := model.Volume{Directory: filepath.Join(root, "notes", "data"), FilesystemUUID: "abcd", Managed: true}
	if err := v.checkPlace(data); err != nil {
		t.Fatal(err)
	}
	data.Preview = true
	if err := v.checkPlace(data); err == nil {
		t.Fatal("preview outside default location")
	}
	data.Preview = false
	data.FilesystemUUID = "ef12"
	if err := v.checkPlace(data); err == nil {
		t.Fatal("wrong UUID")
	}
}
