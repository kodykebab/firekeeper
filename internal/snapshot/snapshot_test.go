package snapshot

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestSaveKeepsCompleteSnapshots(t *testing.T) {
	directory := Directory{Path: filepath.Join(t.TempDir(), "snapshots"), Keep: 2}
	if newest, err := directory.Newest(); err != nil || !newest.IsZero() {
		t.Errorf("an empty directory: %v, %v", newest, err)
	}
	for second := int64(1); second <= 3; second++ {
		if err := directory.Save(time.Unix(second, 0), strings.NewReader("good")); err != nil {
			t.Fatal(err)
		}
	}
	broken := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := directory.Save(time.Unix(4, 0), broken); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a broken download: %v", err)
	}
	newest, err := directory.Newest()
	if err != nil || !newest.Equal(time.Unix(3, 0)) {
		t.Errorf("newest: %v, %v", newest, err)
	}
	entries, err := os.ReadDir(directory.Path)
	if err != nil || len(entries) != 2 {
		t.Errorf("files: %v, %v", entries, err)
	}
}
