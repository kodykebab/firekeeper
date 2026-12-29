package model

// ContainerSettings is what an agent reads from an existing container, so that a container of Firekeeper can take its place.
type ContainerSettings struct {
	// ID is the full ID of the existing container.
	ID string `json:"id"`
	// Container has the exact image and only plain values. Its mounts are in Mounts.
	Container   Container  `json:"container"`
	Mounts      []OldMount `json:"mounts,omitempty"`
	StopTimeout Duration   `json:"stop_timeout,omitempty"`
	// ImageHealth means that the health check of the image runs. HealthCommand is any other check.
	ImageHealth   bool   `json:"image_health,omitempty"`
	HealthCommand string `json:"health_command,omitempty"`
	// Project is the name of the compose project, or "".
	Project string `json:"project,omitempty"`
	// Names are the names by which other containers reach it. Neighbors are the running containers in the same networks,
	// by ID.
	Names     []string          `json:"names,omitempty"`
	Neighbors map[string]string `json:"neighbors,omitempty"`
	// DependsOn has the names of the compose services that must start first.
	DependsOn map[string]Condition `json:"depends_on,omitempty"`
	// Notes say what a new container has no more. Problems say why it cannot take the place.
	Notes    []string `json:"notes,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// OldMount is one mount of an existing container. A single file has its content instead of a volume.
type OldMount struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Volume   Volume `json:"volume,omitzero"`
	File     []byte `json:"file,omitempty"`
}
