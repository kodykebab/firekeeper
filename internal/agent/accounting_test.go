package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestVolumeAccounting(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(data, "file")
	if err := os.WriteFile(file, make([]byte, 1<<16), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, file+"2"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(data, "outside")); err != nil {
		t.Fatal(err)
	}
	n, err := allocatedBytes(t.Context(), data)
	if err != nil || n < 1<<16 || n >= 2<<16 {
		t.Fatalf("size %d: %v", n, err)
	}
	if _, err := allocatedBytes(t.Context(), filepath.Join(data, "outside")); err == nil {
		t.Fatal("followed a symlink")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := allocatedBytes(ctx, data); err == nil {
		t.Fatal("reported partial usage")
	}
	dirs := make([]string, 17)
	for i := range dirs {
		dirs[i] = filepath.Join(root, "gone")
	}
	dirs[16] = data
	var scan directoryScan
	scan.sample(t.Context(), dirs)
	before := scan.readings
	scan.sample(t.Context(), dirs)
	if before[16].Bytes != nil || scan.readings[16].Bytes == nil || scan.readings[0].Bytes != nil {
		t.Fatal("incorrect rotation or missing data")
	}
}
