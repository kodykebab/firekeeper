package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPackSource(t *testing.T) {
	directory := t.TempDir()
	for name, content := range map[string]string{
		".dockerignore":     "node_modules\n*.env\nbuild/*\n!build/keep\ndeploy\n",
		"deploy/Dockerfile": "FROM scratch\n", "deploy/notes": "x", "main.go": "package main\n", "local.env": "SECRET=1\n",
		"node_modules/left/pad.js": "x", "build/old": "x", "build/keep": "x", "src/a.go": "package src\n",
	} {
		path := filepath.Join(directory, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("main.go", filepath.Join(directory, "link")); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	if err := packSource(&packed, directory, "deploy/Dockerfile"); err != nil {
		t.Fatal(err)
	}
	var names []string
	archive := tar.NewReader(&packed)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Uid != 0 || header.Uname != "" || header.Name == "link" && header.Linkname != "main.go" {
			t.Errorf("header %+v", header)
		}
		names = append(names, header.Name)
	}
	slices.Sort(names)
	if want := []string{".dockerignore", "build/", "build/keep", "deploy/Dockerfile", "link", "main.go", "src/", "src/a.go"}; !slices.Equal(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}
