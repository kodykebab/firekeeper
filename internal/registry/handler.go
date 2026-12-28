package registry

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)

// ServeHTTP answers the calls of a push and a pull.
func (s *Store) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	s.routes.ServeHTTP(writer, request)
}

func (s *Store) newRoutes() *http.ServeMux {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /v2/{$}", func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusOK) })
	for pattern, handle := range map[string]func(http.ResponseWriter, *http.Request) error{
		// GET also covers HEAD.
		"GET /v2/{name}/blobs/{digest}":            s.readBlob,
		"POST /v2/{name}/blobs/uploads/{$}":        s.startUpload,
		"PATCH /v2/{name}/blobs/uploads/{upload}":  s.continueUpload,
		"PUT /v2/{name}/blobs/uploads/{upload}":    s.finishUpload,
		"DELETE /v2/{name}/blobs/uploads/{upload}": s.cancelUpload,
		"GET /v2/{name}/manifests/{reference}":     s.readManifest,
		"PUT /v2/{name}/manifests/{reference}":     s.writeManifest,
	} {
		routes.HandleFunc(pattern, func(writer http.ResponseWriter, request *http.Request) {
			// These names become file names.
			for _, name := range []string{"name", "upload"} {
				if value := request.PathValue(name); value != "" && !namePattern.MatchString(value) {
					http.Error(writer, "the name is not valid", http.StatusBadRequest)
					return
				}
			}
			if err := handle(writer, request); err != nil {
				fail(writer, err)
			}
		})
	}
	return routes
}

func fail(writer http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "UNKNOWN"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		status, code, err = http.StatusNotFound, "NOT_FOUND", errors.New("the registry does not have this")
	case errors.Is(err, errDigest):
		status, code = http.StatusBadRequest, "DIGEST_INVALID"
	case errors.Is(err, errMissing):
		status, code = http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN"
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	json.NewEncoder(writer).Encode(map[string]any{"errors": []map[string]string{{"code": code, "message": err.Error()}}})
}

func (s *Store) readBlob(writer http.ResponseWriter, request *http.Request) error {
	digest := request.PathValue("digest")
	file, err := s.find("blobs", digest)
	if err != nil {
		return err
	}
	defer file.Close()
	return serve(writer, request, file, digest, "application/octet-stream")
}

func serve(writer http.ResponseWriter, request *http.Request, file *os.File, digest, contentType string) error {
	information, err := file.Stat()
	if err != nil {
		return err
	}
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Docker-Content-Digest", digest)
	http.ServeContent(writer, request, "", information.ModTime(), file)
	return nil
}

func (s *Store) startUpload(writer http.ResponseWriter, request *http.Request) error {
	upload := rand.Text()
	file, err := os.OpenFile(s.upload(upload), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	accepted(writer, request.PathValue("name"), upload, 0)
	return nil
}

func (s *Store) upload(id string) string { return filepath.Join(s.directory, "uploads", id) }

func accepted(writer http.ResponseWriter, name, upload string, size int64) {
	writer.Header().Set("Location", "/v2/"+name+"/blobs/uploads/"+upload)
	writer.Header().Set("Docker-Upload-UUID", upload)
	writer.Header().Set("Range", "0-"+strconv.FormatInt(max(size-1, 0), 10))
	writer.WriteHeader(http.StatusAccepted)
}

func (s *Store) continueUpload(writer http.ResponseWriter, request *http.Request) error {
	size, err := s.extend(request)
	if err != nil {
		return err
	}
	accepted(writer, request.PathValue("name"), request.PathValue("upload"), size)
	return nil
}

// extend adds the body to an upload and returns its new size.
func (s *Store) extend(request *http.Request) (int64, error) {
	file, err := os.OpenFile(s.upload(request.PathValue("upload")), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return 0, err
	}
	_, err = io.Copy(file, request.Body)
	information, statErr := file.Stat()
	if err := errors.Join(err, statErr, file.Close()); err != nil {
		return 0, err
	}
	return information.Size(), nil
}

func (s *Store) finishUpload(writer http.ResponseWriter, request *http.Request) error {
	digest := request.URL.Query().Get("digest")
	if !digestPattern.MatchString(digest) {
		return errDigest
	}
	if _, err := s.extend(request); err != nil {
		return err
	}
	if err := s.finish(s.upload(request.PathValue("upload")), digest); err != nil {
		return err
	}
	created(writer, "/v2/"+request.PathValue("name")+"/blobs/"+digest, digest)
	return nil
}

func created(writer http.ResponseWriter, location, digest string) {
	writer.Header().Set("Location", location)
	writer.Header().Set("Docker-Content-Digest", digest)
	writer.WriteHeader(http.StatusCreated)
}

func (s *Store) cancelUpload(writer http.ResponseWriter, request *http.Request) error {
	if err := os.Remove(s.upload(request.PathValue("upload"))); err != nil {
		return err
	}
	writer.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Store) readManifest(writer http.ResponseWriter, request *http.Request) error {
	digest := request.PathValue("reference")
	if !digestPattern.MatchString(digest) {
		if !namePattern.MatchString(digest) {
			return fs.ErrNotExist
		}
		content, err := os.ReadFile(s.tag(request.PathValue("name"), digest))
		if err != nil {
			return err
		}
		digest = string(content)
	}
	file, err := s.find("manifests", digest)
	if err != nil {
		return err
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	parsed, err := parse(content)
	if err != nil {
		return err
	}
	return serve(writer, request, file, digest, parsed.contentType())
}

func (s *Store) writeManifest(writer http.ResponseWriter, request *http.Request) error {
	reference := request.PathValue("reference")
	content, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maximumManifest))
	if err != nil {
		return err
	}
	if !digestPattern.MatchString(reference) && !namePattern.MatchString(reference) {
		return fmt.Errorf("%w: %s", errDigest, reference)
	}
	digest, err := s.saveManifest(request.PathValue("name"), reference, content)
	if err != nil {
		return err
	}
	if digestPattern.MatchString(reference) && reference != digest {
		return errDigest
	}
	created(writer, "/v2/"+request.PathValue("name")+"/manifests/"+digest, digest)
	return nil
}
