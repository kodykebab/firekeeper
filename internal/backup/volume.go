package backup

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/kopia/kopia/fs"
)

// volume is the root of a volume, without what Firekeeper itself keeps in it.
type volume struct {
	fs.Directory
	name string
}

func (v volume) Name() string { return v.name }

func (v volume) Iterate(ctx context.Context) (fs.DirectoryIterator, error) {
	entries, err := v.Directory.Iterate(ctx)
	return userEntries{entries}, err
}

type userEntries struct{ fs.DirectoryIterator }

func (e userEntries) Next(ctx context.Context) (fs.Entry, error) {
	for {
		entry, err := e.DirectoryIterator.Next(ctx)
		if err != nil || entry == nil || belongsToUser(entry.Name()) {
			return entry, err
		}
		entry.Close()
	}
}

// dumpReader reads the output of a dump command from the agent. The command starts with the first read.
type dumpReader struct {
	open func() (*http.Response, error)
	body io.ReadCloser
}

func (h *Helper) dump(ctx context.Context, name string) *dumpReader {
	return &dumpReader{open: func() (*http.Response, error) {
		return h.agent.call(ctx, http.MethodGet, "/dumps/"+url.PathEscape(name), nil)
	}}
}

func (d *dumpReader) Read(to []byte) (int, error) {
	if d.body == nil {
		response, err := d.open()
		if err != nil {
			// An agent that ends gives an error with io.EOF in it, which Kopia takes for the end of the dump.
			return 0, fmt.Errorf("the dump did not start: %v", err)
		}
		d.body = response.Body
	}
	return d.body.Read(to)
}

func (d *dumpReader) Close() error {
	if d.body == nil {
		return nil
	}
	return d.body.Close()
}
