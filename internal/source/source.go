// Package source packs the source of an app for a build.
package source

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

const ignoreFile = ".dockerignore"

// Pack writes a directory as a tar archive, without the files that .dockerignore names.
func Pack(to io.Writer, directory, dockerfile string) error {
	patterns, err := os.ReadFile(filepath.Join(directory, ignoreFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	files, err := newFilter(patterns, dockerfile)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(to)
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(directory, path)
		if err != nil || name == "." {
			return err
		}
		name = filepath.ToSlash(name)
		if isReserved(name, dockerfile) {
			return nil
		}
		keep, err := files.keeps(name, entry.IsDir())
		if err != nil {
			return err
		}
		if keep {
			return addFile(archive, path, name, entry)
		}
		// A line with "!" can bring back a file in an ignored directory.
		if entry.IsDir() && !files.ignored.Exclusions() && !strings.HasPrefix(dockerfile, name+"/") {
			return filepath.SkipDir
		}
		return nil
	})
	if err == nil {
		err = addFunctions(archive, dockerfile)
	}
	return errors.Join(err, archive.Close())
}

// ErrNoDirectory means that the archive has nothing in the directory of the app.
var ErrNoDirectory = errors.New("the directory of the app does not exist")

// Repack writes the directory of an app from an archive whose files are all in one top directory. Patterns is the content
// of the .dockerignore file of the app.
func Repack(to io.Writer, from io.Reader, directory string, patterns []byte, dockerfile string) error {
	files, err := newFilter(patterns, dockerfile)
	if err != nil {
		return err
	}
	source, archive, found := tar.NewReader(from), tar.NewWriter(to), false
	for {
		header, err := source.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name, inside := within(header.Name, directory)
		found = found || inside
		if !inside || name == "" || isReserved(name, dockerfile) {
			continue
		}
		keep, err := files.keeps(name, header.Typeflag == tar.TypeDir)
		if err != nil {
			return err
		}
		if !keep {
			continue
		}
		if header.Name = name; header.Typeflag == tar.TypeDir {
			header.Name += "/"
		}
		// The writer chooses the format for the new name.
		header.PAXRecords, header.Format = nil, tar.FormatUnknown
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(archive, source); err != nil {
			return err
		}
	}
	if !found {
		return ErrNoDirectory
	}
	if err := addFunctions(archive, dockerfile); err != nil {
		return err
	}
	return archive.Close()
}

// within returns the name of an entry below the directory of the app. The first part of the name is the top directory.
func within(name, directory string) (inside string, found bool) {
	// The slash in front keeps ".." from leaving the archive.
	_, name, _ = strings.Cut(path.Clean("/" + name)[1:], "/")
	if directory == "" || name == directory {
		return strings.TrimPrefix(name, directory), true
	}
	return strings.CutPrefix(name, directory+"/")
}

// filter applies the lines of a .dockerignore file. A directory comes before its files.
type filter struct {
	ignored    *patternmatcher.PatternMatcher
	parents    map[string]patternmatcher.MatchInfo
	dockerfile string
}

func newFilter(content []byte, dockerfile string) (*filter, error) {
	patterns, err := ignorefile.ReadAll(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	ignored, err := patternmatcher.New(patterns)
	return &filter{ignored: ignored, parents: map[string]patternmatcher.MatchInfo{}, dockerfile: dockerfile}, err
}

func (f *filter) keeps(name string, directory bool) (bool, error) {
	skip, match, err := f.ignored.MatchesUsingParentResults(filepath.FromSlash(name), f.parents[path.Dir(name)])
	if directory {
		f.parents[name] = match
	}
	return !skip || name == f.dockerfile, err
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
