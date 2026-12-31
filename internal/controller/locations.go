package controller

import (
	"maps"
	"slices"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// storageLocation chooses only for a new directory. Existing volumes keep their paths.
func storageLocation(node store.Node, rules model.Placement) (string, model.StorageLocation) {
	info := node.Information
	locations := info.Locations
	if rules.Location != "" && rules.Location != "default" {
		return rules.Location, locations[rules.Location]
	}
	primary := locations["default"]
	primary.Directory, primary.Filesystem = info.VolumeDirectory, info.VolumeFilesystem
	if rules.Location == "" && rules.Storage != "" && primary.Class != rules.Storage {
		for _, name := range slices.Sorted(maps.Keys(locations)) {
			if loc := locations[name]; loc.Class == rules.Storage {
				return name, loc
			}
		}
	}
	return "default", primary
}

func storageLocations(node store.Node) []*pb.StorageLocation {
	var rows []*pb.StorageLocation
	for _, name := range slices.Sorted(maps.Keys(node.Information.Locations)) {
		loc := node.Information.Locations[name]
		rows = append(rows, &pb.StorageLocation{Name: name, Directory: loc.Directory, Filesystem: loc.Filesystem, StorageClass: loc.Class, Mount: loc.Mount})
	}
	return rows
}
