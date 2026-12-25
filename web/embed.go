// Package web holds the built UI.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var files embed.FS

// Files returns the built UI. It has no index.html when nobody built the UI before the program.
func Files() fs.FS {
	built, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err) // the path is a constant
	}
	return built
}
