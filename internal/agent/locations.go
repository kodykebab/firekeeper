package agent

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func (c Configuration) checkLocations() error {
	if len(c.Locations) > 16 {
		return errors.New("at most 16 additional locations are supported")
	}
	if err := (model.Placement{Storage: c.StorageClass}).Validate(""); err != nil {
		return err
	}
	roots := []string{filepath.Clean(c.Volumes), filepath.Clean(c.Directory)}
	for name, loc := range c.Locations {
		if name == "" || name == "default" || loc.Filesystem == "" || !filepath.IsAbs(loc.Directory) || loc.Directory == "/" || filepath.Clean(loc.Directory) != loc.Directory {
			return fmt.Errorf("location %q needs a unique name, absolute directory and filesystem UUID", name)
		}
		if err := (model.Placement{Storage: loc.Class, Location: name}).Validate(""); err != nil {
			return err
		}
		for _, root := range roots {
			if strings.HasPrefix(root+"/", loc.Directory+"/") || strings.HasPrefix(loc.Directory+"/", root+"/") {
				return fmt.Errorf("location %s overlaps another directory", name)
			}
		}
		roots = append(roots, loc.Directory)
	}
	return nil
}

func (a *Agent) registerLocations(message *pb.Register) {
	add := func(name string, loc model.StorageLocation) {
		mount, detected := volume.Storage(loc.Directory)
		if loc.Class == "" {
			loc.Class = detected
		}
		message.Locations = append(message.Locations, &pb.StorageLocation{Name: name, Directory: loc.Directory, Filesystem: loc.Filesystem, StorageClass: loc.Class, Mount: mount})
	}
	if message.VolumeDirectory != "" {
		add("default", model.StorageLocation{Directory: message.VolumeDirectory, Filesystem: message.VolumeFilesystem, Class: a.volumes.storageClass})
	}
	for _, name := range slices.Sorted(maps.Keys(a.volumes.locations)) {
		loc := a.volumes.locations[name]
		info, err := os.Lstat(loc.Directory)
		if err != nil || !info.IsDir() {
			a.log.Warn("storage location needs an existing directory", "location", name)
			continue
		}
		if problem := a.volumes.check(model.Volume{Directory: loc.Directory, FilesystemUUID: loc.Filesystem}); problem != "" {
			a.log.Warn("storage location unavailable", "location", name, "problem", problem)
			continue
		}
		add(name, loc)
	}
}
