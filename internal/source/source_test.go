package source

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
		"deploy/Dockerfile": "FROM scratch\n", "deploy/notes": "x", "main.go": "package source\n", "local.env": "SECRET=1\n",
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
	if err := Pack(&packed, directory, "deploy/Dockerfile"); err != nil {
		t.Fatal(err)
	}
	names := entries(t, &packed)
	if want := []string{".dockerignore", "build/", "build/keep", "deploy/Dockerfile", "link", "main.go", "src/", "src/a.go"}; !slices.Equal(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}

// TestPackFunctions checks that a directory cannot replace the server of the functions.
func TestPackFunctions(t *testing.T) {
	directory := t.TempDir()
	if err := errors.Join(os.Mkdir(filepath.Join(directory, ".firekeeper"), 0o755), os.WriteFile(filepath.Join(directory, ".firekeeper", "server.mjs"), []byte("other"), 0o644),
		os.WriteFile(filepath.Join(directory, "hello.js"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	if err := Pack(&packed, directory, FunctionsDockerfile); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(packed.Bytes(), []byte("other")) {
		t.Error("the archive has the file of the directory")
	}
	if names := entries(t, &packed); !slices.Equal(names, []string{".firekeeper/Dockerfile", ".firekeeper/server.mjs", "hello.js"}) {
		t.Errorf("got %q", names)
	}
}

// entries returns the sorted names in an archive.
func entries(t *testing.T, packed io.Reader) (names []string) {
	t.Helper()
	archive := tar.NewReader(packed)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			slices.Sort(names)
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Uid != 0 || header.Uname != "" || header.Name == "link" && header.Linkname != "main.go" {
			t.Errorf("header %+v", header)
		}
		names = append(names, header.Name)
	}
}

func TestRepack(t *testing.T) {
	var repository bytes.Buffer
	archive := tar.NewWriter(&repository)
	add := func(kind byte, name string) {
		header := &tar.Header{Typeflag: kind, Name: name, Mode: 0o644}
		switch kind {
		case tar.TypeXGlobalHeader:
			header = &tar.Header{Typeflag: kind, Name: name, PAXRecords: map[string]string{"comment": "a commit"}}
		case tar.TypeSymlink:
			header.Linkname = "main.go"
		case tar.TypeReg:
			header.Size = 1
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if kind == tar.TypeReg {
			archive.Write([]byte("x"))
		}
	}
	add(tar.TypeXGlobalHeader, "pax_global_header")
	for _, name := range []string{"top/", "top/Dockerfile", "top/apps/", "top/apps/web/", "top/apps/web/main.go", "top/apps/web/Dockerfile", "top/apps/web/docs/", "top/apps/web/docs/a", "top/apps/website/", "top/apps/website/b"} {
		kind := byte(tar.TypeReg)
		if name[len(name)-1] == '/' {
			kind = tar.TypeDir
		}
		add(kind, name)
	}
	add(tar.TypeSymlink, "top/apps/web/link")
	add(tar.TypeReg, "top/../../../outside")
	archive.Close()
	for _, test := range []struct {
		directory, ignored string
		want               []string
	}{
		{"apps/web", "docs\nDockerfile\n", []string{"Dockerfile", "link", "main.go"}},
		{"apps", "web\n", []string{"website/", "website/b"}},
		{"", "apps\n", []string{"Dockerfile"}},
	} {
		var packed bytes.Buffer
		if err := Repack(&packed, bytes.NewReader(repository.Bytes()), test.directory, []byte(test.ignored), "Dockerfile"); err != nil {
			t.Fatal(err)
		}
		if names := entries(t, &packed); !slices.Equal(names, test.want) {
			t.Errorf("%q: got %q, want %q", test.directory, names, test.want)
		}
	}
	if err := Repack(io.Discard, bytes.NewReader(repository.Bytes()), "app", nil, "Dockerfile"); !errors.Is(err, ErrNoDirectory) {
		t.Errorf("a missing directory: %v", err)
	}
}
