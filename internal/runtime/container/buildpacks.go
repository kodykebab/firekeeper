package container

import (
	"archive/tar"
	"bytes"
	"context"
	_ "embed"
	"io"

	"github.com/moby/moby/client"
)

// buildpacksDockerfile builds an app without a Dockerfile of its own.
//
//go:embed buildpacks.Dockerfile
var buildpacksDockerfile []byte

const (
	// buildpacksName is where the Dockerfile is in the archive. The build deletes it from the app.
	buildpacksName = ".firekeeper.Dockerfile"
	// labelStage marks the first stage of such a build. Docker keeps its layers without a name.
	labelStage = "io.firekeeper.buildpacks=stage"
)

// withBuildpacks puts the Dockerfile in front of the source.
func withBuildpacks(source io.Reader) (io.Reader, error) {
	var first bytes.Buffer
	archive := tar.NewWriter(&first)
	if err := archive.WriteHeader(&tar.Header{Name: buildpacksName, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(buildpacksDockerfile))}); err != nil {
		return nil, err
	}
	if _, err := archive.Write(buildpacksDockerfile); err != nil {
		return nil, err
	}
	// Close would write the end of the archive, and the source follows.
	if err := archive.Flush(); err != nil {
		return nil, err
	}
	return io.MultiReader(&first, source), nil
}

// removeStages deletes what the first stage leaves. A node does one build at a time.
func (d *Driver) removeStages(ctx context.Context) error {
	_, err := d.client.ImagePrune(ctx, client.ImagePruneOptions{Filters: client.Filters{}.Add("dangling", "true").Add("label", labelStage)})
	return err
}
