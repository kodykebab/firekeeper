package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadBackup(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.agent.Dump = func(_ context.Context, workload string, output io.Writer) error {
		_, err := io.WriteString(output, "dump of "+workload)
		return err
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)
	b.write("photos/2026/big", string(big))
	b.write("photos/a note \"x\".txt", "")
	b.write("zero", "0")
	if err := os.Symlink("/etc/passwd", filepath.Join(b.volume, "link")); err != nil {
		t.Fatal(err)
	}
	b.must(b.create("one", "db"))
	b.write("zero", "changed later")

	for path, want := range map[string]string{
		"":               "data DIRECTORY, dump_files DIRECTORY, manifest.yaml FILE",
		"dump_files":     "db FILE",
		"data":           "photos DIRECTORY, link OTHER, zero FILE",
		"data/photos":    "2026 DIRECTORY, a note \"x\".txt FILE",
		"none":           "error: the backup has no \"none\"",
		"data/none/none": "error: the backup has no \"data/none/none\"",
		"data/zero":      "error: \"data/zero\" is no directory",
		"data/..":        "error: the backup has no \"data/..\"",
		"data/link/x":    "error: \"data/link\" is no directory",
		"/data":          "error: the backup has no \"/data\"",
	} {
		result, err := b.do(Job{Read: &ReadJob{BackupID: "one", Path: path, List: true}})
		var found []string
		if err != nil {
			found = append(found, "error: "+err.Error())
		} else {
			for _, file := range result.Listed.Files {
				found = append(found, file.Name+" "+string(file.Kind))
				if file.Name == "zero" && (file.SizeBytes != 1 || file.ModifiedAt.IsZero()) || file.Name == "db" && file.SizeBytes != 10 {
					t.Errorf("%s: %+v", path, file)
				}
			}
		}
		if text := strings.Join(found, ", "); text != want {
			t.Errorf("%q lists %s, want %s", path, text, want)
		}
	}

	for path, want := range map[string]string{
		"data/photos/2026/big": string(big), "data/zero": "0", "data/photos/a note \"x\".txt": "", "dump_files/db": "dump of db", "manifest.yaml": manifestText,
		"data": "error: \"data\" is no file", "data/link": "error: \"data/link\" is no file", "": "error: the backup has no \"\"",
	} {
		var content bytes.Buffer
		b.agent.File = &content
		if _, err := b.do(Job{Read: &ReadJob{BackupID: "one", Path: path}}); err != nil {
			content.WriteString("error: " + err.Error())
		}
		if content.String() != want {
			t.Errorf("%q has %.80q, want %.80q", path, content.String(), want)
		}
	}

	b.agent.File = brokenWriter{}
	if _, err := b.do(Job{Read: &ReadJob{BackupID: "one", Path: "data/photos/2026/big"}}); err == nil || !strings.Contains(err.Error(), "the reader is gone") {
		t.Errorf("a download that nobody takes: %v", err)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("the reader is gone") }
