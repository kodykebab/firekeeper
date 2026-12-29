// Package registry keeps the images of deployed apps on one node. It serves the part of the OCI
// distribution API that Docker and Podman use to push and to pull.
package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// graceTime protects an image until the controller had the time to name it.
	graceTime       = 24 * time.Hour
	maximumManifest = 4 << 20
)

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// Store holds blobs and manifests by their digest, and tags that name a manifest.
type Store struct {
	directory string
	// mutex keeps the cleanup away from a push that relies on an existing blob.
	mutex  sync.RWMutex
	routes *http.ServeMux
}

// Open returns the store in an existing directory.
func Open(directory string) (*Store, error) {
	// A missing directory can be a disk that is not mounted, so nothing creates it.
	if information, err := os.Stat(directory); err != nil {
		return nil, err
	} else if !information.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", directory)
	}
	for _, name := range []string{"blobs", "manifests", "tags", "uploads"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	store := &Store{directory: directory}
	store.routes = store.newRoutes()
	return store, nil
}

func (s *Store) path(kind, digest string) string {
	return filepath.Join(s.directory, kind, strings.TrimPrefix(digest, "sha256:"))
}

// find opens a blob or a manifest. It also renews its age, because a push skips what exists.
func (s *Store) find(kind, digest string) (*os.File, error) {
	if !digestPattern.MatchString(digest) {
		return nil, fs.ErrNotExist
	}
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	path := s.path(kind, digest)
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		return nil, err
	}
	return os.Open(path)
}

// finish checks the content of a complete upload and gives it its name.
func (s *Store) finish(upload, digest string) error {
	file, err := os.Open(upload)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.Join(errDigest, os.Remove(upload))
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return rename(upload, s.path("blobs", digest))
}

var (
	errDigest  = errors.New("the content does not match its digest")
	errMissing = errors.New("the image refers to content that is not here")
)

// saveManifest saves a manifest whose content is complete, and the tag that names it.
func (s *Store) saveManifest(repository, tag string, content []byte) (digest string, err error) {
	sum := sha256.Sum256(content)
	digest = "sha256:" + hex.EncodeToString(sum[:])
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	parsed, err := parse(content)
	if err != nil {
		return "", err
	}
	for kind, digests := range map[string][]string{"blobs": parsed.blobs(), "manifests": parsed.children()} {
		for _, needed := range digests {
			if !digestPattern.MatchString(needed) {
				return "", errMissing
			}
			if _, err := os.Stat(s.path(kind, needed)); err != nil {
				return "", errMissing
			}
		}
	}
	if err := s.write(s.path("manifests", digest), content); err != nil {
		return "", err
	}
	if digestPattern.MatchString(tag) {
		return digest, nil
	}
	return digest, s.write(s.tag(repository, tag), []byte(digest))
}

func (s *Store) tag(repository, tag string) string {
	return filepath.Join(s.directory, "tags", repository+"@"+tag)
}

func (s *Store) write(path string, content []byte) error {
	file, err := os.CreateTemp(filepath.Join(s.directory, "uploads"), "")
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return rename(file.Name(), path)
}

// rename returns after the new name is on the disk, because the controller then relies on the image.
func rename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

// manifest is an image, or an index of images.
type manifest struct {
	MediaType string  `json:"mediaType"`
	Config    entry   `json:"config"`
	Layers    []entry `json:"layers"`
	Manifests []entry `json:"manifests"`
}

type entry struct {
	Digest string `json:"digest"`
}

func parse(content []byte) (parsed manifest, err error) {
	err = json.Unmarshal(content, &parsed)
	return parsed, err
}

// contentType returns the media type. The OCI format may leave it out.
func (m manifest) contentType() string {
	switch {
	case m.MediaType != "":
		return m.MediaType
	case len(m.Manifests) > 0:
		return "application/vnd.oci.image.index.v1+json"
	}
	return "application/vnd.oci.image.manifest.v1+json"
}

func (m manifest) blobs() (digests []string) {
	if m.Config.Digest != "" {
		digests = append(digests, m.Config.Digest)
	}
	for _, layer := range m.Layers {
		digests = append(digests, layer.Digest)
	}
	return digests
}

func (m manifest) children() (digests []string) {
	for _, child := range m.Manifests {
		digests = append(digests, child.Digest)
	}
	return digests
}

// Clean deletes everything that no image in the list needs and that is older than a day.
func (s *Store) Clean(images []string, now time.Time) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	needed := map[string]bool{}
	recent, err := s.recent(now)
	if err != nil {
		return err
	}
	for _, digest := range append(recent, images...) {
		if err := s.need(digest, needed); err != nil {
			return err
		}
	}
	for _, kind := range []string{"manifests", "blobs", "uploads"} {
		if err := s.eachOld(kind, now, func(name string) error {
			if needed["sha256:"+name] {
				return nil
			}
			return os.Remove(filepath.Join(s.directory, kind, name))
		}); err != nil {
			return err
		}
	}
	return s.eachOld("tags", now, func(name string) error {
		digest, err := os.ReadFile(filepath.Join(s.directory, "tags", name))
		if err != nil || needed[string(digest)] {
			return err
		}
		return os.Remove(filepath.Join(s.directory, "tags", name))
	})
}

// need marks an image and all its parts. An image that is not here needs nothing.
func (s *Store) need(digest string, needed map[string]bool) error {
	if !digestPattern.MatchString(digest) || needed[digest] {
		return nil
	}
	content, err := os.ReadFile(s.path("manifests", digest))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	parsed, err := parse(content)
	if err != nil {
		return fmt.Errorf("the image %s is damaged: %w", digest, err)
	}
	needed[digest] = true
	for _, blob := range parsed.blobs() {
		needed[blob] = true
	}
	for _, child := range parsed.children() {
		if err := s.need(child, needed); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) recent(now time.Time) (digests []string, err error) {
	entries, err := os.ReadDir(filepath.Join(s.directory, "manifests"))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		information, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if now.Sub(information.ModTime()) < graceTime {
			digests = append(digests, "sha256:"+entry.Name())
		}
	}
	return digests, nil
}

func (s *Store) eachOld(kind string, now time.Time, use func(name string) error) error {
	entries, err := os.ReadDir(filepath.Join(s.directory, kind))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		information, err := entry.Info()
		if err != nil {
			return err
		}
		if now.Sub(information.ModTime()) < graceTime {
			continue
		}
		if err := use(entry.Name()); err != nil {
			return err
		}
	}
	return nil
}
