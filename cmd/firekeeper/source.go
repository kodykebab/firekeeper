package main

import (
	"archive/tar"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

// packSource writes a directory as a tar archive, without the files that .dockerignore names.
func packSource(to io.Writer, directory, dockerfile string) error {
	ignored, err := ignoredFiles(directory)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(to)
	parents := map[string]patternmatcher.MatchInfo{}
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(directory, path)
		if err != nil || name == "." {
			return err
		}
		skip, match, err := ignored.MatchesUsingParentResults(name, parents[filepath.Dir(name)])
		if err != nil {
			return err
		}
		if entry.IsDir() {
			parents[name] = match
		}
		name = filepath.ToSlash(name)
		if !skip || name == dockerfile {
			return addFile(archive, path, name, entry)
		}
		// A line with "!" can bring back a file in an ignored directory.
		if entry.IsDir() && !ignored.Exclusions() && !strings.HasPrefix(dockerfile, name+"/") {
			return filepath.SkipDir
		}
		return nil
	})
	return errors.Join(err, archive.Close())
}

func ignoredFiles(directory string) (*patternmatcher.PatternMatcher, error) {
	file, err := os.Open(filepath.Join(directory, ".dockerignore"))
	if errors.Is(err, fs.ErrNotExist) {
		return patternmatcher.New(nil)
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	patterns, err := ignorefile.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return patternmatcher.New(patterns)
}

func addFile(archive *tar.Writer, path, name string, entry fs.DirEntry) error {
	information, err := entry.Info()
	if err != nil {
		return err
	}
	link := ""
	switch {
	case information.Mode()&fs.ModeSymlink != 0:
		if link, err = os.Readlink(path); err != nil {
			return err
		}
	case !information.Mode().IsRegular() && !information.IsDir():
		return nil // a socket or a device is no source
	}
	header, err := tar.FileInfoHeader(information, link)
	if err != nil {
		return err
	}
	// The user of this computer means nothing on the build node.
	header.Name, header.Uid, header.Gid, header.Uname, header.Gname = name, 0, 0, "", ""
	if information.IsDir() {
		header.Name += "/"
	}
	if err := archive.WriteHeader(header); err != nil || !information.Mode().IsRegular() {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(archive, file)
	return err
}
