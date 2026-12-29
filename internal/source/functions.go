package source

import (
	"archive/tar"
	"embed"
	"strings"
)

// FunctionsDockerfile builds a directory whose files are functions. The archive gets it together with a small server.
const FunctionsDockerfile = functionsDirectory + "/Dockerfile"

const functionsDirectory = ".firekeeper"

//go:embed functions
var functionFiles embed.FS

// isReserved reports whether the archive gets its own file with this name.
func isReserved(name, dockerfile string) bool {
	return dockerfile == FunctionsDockerfile && (name == functionsDirectory || strings.HasPrefix(name, functionsDirectory+"/"))
}

// addFunctions does nothing for another kind of app.
func addFunctions(archive *tar.Writer, dockerfile string) error {
	if dockerfile != FunctionsDockerfile {
		return nil
	}
	for _, name := range []string{"Dockerfile", "server.mjs"} {
		content, err := functionFiles.ReadFile("functions/" + name)
		if err != nil {
			return err
		}
		if err := archive.WriteHeader(&tar.Header{Name: functionsDirectory + "/" + name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			return err
		}
		if _, err := archive.Write(content); err != nil {
			return err
		}
	}
	return nil
}
