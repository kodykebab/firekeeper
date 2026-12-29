package container

import (
	"archive/tar"
	"bytes"
	"context"
	_ "embed"
	"io"
	"maps"
	"slices"

	"github.com/moby/moby/client"
)

// buildpacksDockerfile builds an app without a Dockerfile of its own.
//
//go:embed buildpacks.Dockerfile
var buildpacksDockerfile []byte

const (
	// buildpacksName is where the Dockerfile is in the archive. The build deletes it from the app.
	buildpacksName = ".firekeeper.Dockerfile"
	// platformName is the directory of the settings in the archive. Each file has the name of a variable.
	platformName = ".firekeeper.platform/env/"
	// labelStage marks the first stage of such a build. Docker keeps its layers without a name.
	labelStage = "io.firekeeper.buildpacks=stage"
)

// withBuildpacks puts the Dockerfile and the settings in front of the source.
func withBuildpacks(source io.Reader, environment map[string]string) (io.Reader, error) {
	files := map[string][]byte{buildpacksName: buildpacksDockerfile}
	for name, text := range environment {
		files[platformName+name] = []byte(text)
	}
	var first bytes.Buffer
	archive := tar.NewWriter(&first)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[name]))}); err != nil {
			return nil, err
		}
		if _, err := archive.Write(files[name]); err != nil {
			return nil, err
		}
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
