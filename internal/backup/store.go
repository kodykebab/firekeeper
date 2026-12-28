package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/filesystem"
)

// maximumBlobBytes is above the largest blob of Kopia, which is about 40 MiB.
const maximumBlobBytes = 128 << 20

// blobsPath is in front of the name of each blob, also in a request from another node.
const blobsPath = "/blobs/"

// blobName keeps each name inside the directory.
var blobName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,199}$`)

// Store answers the requests for the blobs of one repository in a directory of this node.
type Store struct {
	// Directory is the target, and Path the repository in it.
	Directory string
	Path      string
	// Problem returns why the directory cannot be used now, or "". A disk can disappear at any time.
	Problem func() string
}

// ServeHTTP reads and writes blobs. The layout is the one of Kopia, so its own program can open the repository too.
func (s Store) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if err := s.serve(writer, request); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, blob.ErrBlobNotFound):
			status = http.StatusNotFound
		case errors.Is(err, blob.ErrInvalidRange):
			status = http.StatusRequestedRangeNotSatisfiable
		}
		http.Error(writer, err.Error(), status)
	}
}

func (s Store) serve(writer http.ResponseWriter, request *http.Request) error {
	if problem := s.Problem(); problem != "" {
		return errors.New(problem)
	}
	ctx := request.Context()
	storage, err := filesystem.New(ctx, &filesystem.Options{Path: filepath.Join(s.Directory, s.Path)}, true)
	if err != nil {
		return err
	}
	defer storage.Close(ctx)
	name, found := strings.CutPrefix(request.URL.Path, blobsPath)
	if !found {
		return errors.New("this is not the path of a blob")
	}
	if name == "" && request.Method == http.MethodGet {
		list, err := blob.ListAllBlobs(ctx, storage, blob.ID(request.FormValue("prefix")))
		if err != nil {
			return err
		}
		return json.NewEncoder(writer).Encode(list)
	}
	if !blobName.MatchString(name) {
		return errors.New("this is not the name of a blob")
	}
	id := blob.ID(name)
	switch request.Method {
	case http.MethodPut:
		return put(ctx, writer, request, storage, id)
	case http.MethodDelete:
		return storage.DeleteBlob(ctx, id)
	case http.MethodGet:
		if request.FormValue("metadata") != "" {
			metadata, err := storage.GetMetadata(ctx, id)
			if err != nil {
				return err
			}
			return json.NewEncoder(writer).Encode(metadata)
		}
		return get(ctx, writer, request, storage, id)
	}
	return errors.New("unknown method")
}

func put(ctx context.Context, writer http.ResponseWriter, request *http.Request, storage blob.Storage, id blob.ID) error {
	content, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maximumBlobBytes))
	if err != nil {
		return err
	}
	metadata := blob.Metadata{BlobID: id, Length: int64(len(content))}
	if err := storage.PutBlob(ctx, id, blobBytes(content), blob.PutOptions{GetModTime: &metadata.Timestamp}); err != nil {
		return err
	}
	return json.NewEncoder(writer).Encode(metadata)
}

func get(ctx context.Context, writer http.ResponseWriter, request *http.Request, storage blob.Storage, id blob.ID) error {
	offset, err := strconv.ParseInt(request.FormValue("offset"), 10, 64)
	if err != nil {
		return err
	}
	length, err := strconv.ParseInt(request.FormValue("length"), 10, 64)
	if err != nil {
		return err
	}
	var content blobBuffer
	if err := storage.GetBlob(ctx, id, offset, length, &content); err != nil {
		return err
	}
	writer.Header().Set("Content-Length", strconv.Itoa(content.Len()))
	_, err = content.WriteTo(writer)
	return err
}

// blobBytes gives a slice the form that Kopia needs.
type blobBytes []byte

func (b blobBytes) Length() int { return len(b) }

func (b blobBytes) Reader() io.ReadSeekCloser { return readCloser{bytes.NewReader(b)} }

func (b blobBytes) WriteTo(writer io.Writer) (int64, error) {
	written, err := writer.Write(b)
	return int64(written), err
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

type blobBuffer struct{ bytes.Buffer }

func (b *blobBuffer) Length() int { return b.Len() }
