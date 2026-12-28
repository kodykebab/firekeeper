package catalog

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
)

const (
	maximumApps = 200
	// maximumDefinitionBytes limits the file of one app.
	maximumDefinitionBytes = 64 << 10
	// maximumUnpackedBytes limits a whole archive, which can have other files too.
	maximumUnpackedBytes = 64 << 20
)

// Definitions are the files of the apps of a catalog by the names of the apps.
type Definitions map[string]string

// Unpack reads the files apps/NAME.yaml of a .tar.gz archive. All files can be in one directory, as in an archive that
// a Git server makes.
func Unpack(archive io.Reader) (Definitions, error) {
	unzipped, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("this is not a .tar.gz archive: %w", err)
	}
	limited := &io.LimitedReader{R: unzipped, N: maximumUnpackedBytes}
	definitions := Definitions{}
	for files := tar.NewReader(limited); ; {
		header, err := files.Next()
		switch {
		case limited.N <= 0:
			return nil, fmt.Errorf("the archive has more than %d MiB", maximumUnpackedBytes>>20)
		case errors.Is(err, io.EOF) && len(definitions) == 0:
			return nil, errors.New("the archive has no file apps/NAME.yaml")
		case errors.Is(err, io.EOF):
			return definitions, nil
		case err != nil:
			return nil, fmt.Errorf("read the archive: %w", err)
		}
		name, isApp := appFile(header)
		if !isApp {
			continue
		}
		if header.Size > maximumDefinitionBytes {
			return nil, fmt.Errorf("%s has more than %d KiB", header.Name, maximumDefinitionBytes>>10)
		}
		if _, exists := definitions[name]; exists || len(definitions) == maximumApps {
			return nil, fmt.Errorf("the archive has two apps with the name %s, or more than %d apps", name, maximumApps)
		}
		content, err := io.ReadAll(files)
		if err != nil {
			return nil, fmt.Errorf("read the archive: %w", err)
		}
		definitions[name] = string(content)
	}
}

func appFile(header *tar.Header) (name string, isApp bool) {
	parts := strings.Split(path.Clean(header.Name), "/")
	if len(parts) == 3 {
		parts = parts[1:]
	}
	name, isYAML := strings.CutSuffix(parts[len(parts)-1], ".yaml")
	return name, header.Typeflag == tar.TypeReg && len(parts) == 2 && parts[0] == "apps" && isYAML
}

// Community returns the apps of a catalog that somebody else keeps, sorted by name. Each one must keep the rules.
func Community(catalog string, definitions Definitions) ([]App, error) {
	var apps []App
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		app, err := parse(name, []byte(definitions[name]))
		if err == nil {
			err = app.check()
		}
		if err != nil {
			return nil, fmt.Errorf("the app %s: %w", name, err)
		}
		app.Catalog = catalog
		apps = append(apps, app)
	}
	return apps, nil
}
