package agent

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"time"
)

// existingContainer returns the ID of the container that the workload took over, or "".
func (s *session) existingContainer(ctx context.Context, workloadID string) string {
	workloads, err := s.store.Workloads(ctx)
	if err != nil {
		s.log.Error("cannot read the workloads", "error", err)
		return ""
	}
	for _, workload := range workloads {
		if intent := workload.Intent; intent.WorkloadID == workloadID && intent.TakesOver() && !workload.Finished {
			return intent.Container.Existing.ID
		}
	}
	return ""
}

// settings writes how another tool configured a container. It has the form of the function that reads logs.
func (s *session) settings(ctx context.Context, id string, _ bool, _ int, output, _ io.Writer) error {
	found, err := s.containers.Settings(ctx, id)
	if err != nil {
		return err
	}
	// Size estimates share one scan budget per container. Access checks use the stream deadline.
	scan, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	found.Mounts = slices.Clone(found.Mounts)
	for index := range found.Mounts {
		mounted := &found.Mounts[index]
		volume := &mounted.Volume
		directory := volume.Directory
		switch {
		case volume.Existing != "":
			exists, err := s.containers.HasVolume(ctx, volume.Existing)
			if err != nil {
				return err
			}
			if !exists {
				found.Problems = append(found.Problems, "the runtime has no volume "+volume.Existing)
				continue
			}
			directory = mounted.RuntimeDirectory
		case directory != "":
			volume.FilesystemUUID, err = s.volumes.filesystem(directory)
			if err != nil {
				found.Problems = append(found.Problems, "the directory "+directory+" cannot be a volume: "+err.Error())
				continue
			}
			if problem := s.volumes.problem(*volume); problem != "" {
				found.Problems = append(found.Problems, "the directory "+directory+" cannot be a volume: "+problem)
				continue
			}
		}
		if filepath.IsAbs(directory) && scan.Err() == nil {
			if size, err := allocatedBytes(scan, directory); err == nil {
				mounted.AllocatedBytes = &size
			}
		}
	}
	found.WritableMountsChecked = true
	content, err := json.Marshal(found)
	if err != nil {
		return err
	}
	_, err = output.Write(content)
	return err
}
