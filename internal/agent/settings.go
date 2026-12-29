package agent

import (
	"context"
	"encoding/json"
	"io"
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
	for index := range found.Mounts {
		volume := &found.Mounts[index].Volume
		if volume.Directory == "" {
			continue
		}
		if volume.FilesystemUUID, err = s.volumes.filesystem(volume.Directory); err != nil {
			found.Problems = append(found.Problems, "the directory "+volume.Directory+" cannot be a volume: "+err.Error())
		}
		if problem := s.volumes.problem(*volume); err == nil && problem != "" {
			found.Problems = append(found.Problems, "the directory "+volume.Directory+" cannot be a volume: "+problem)
		}
	}
	content, err := json.Marshal(found)
	if err != nil {
		return err
	}
	_, err = output.Write(content)
	return err
}
