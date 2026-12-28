package container

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNameServers(t *testing.T) {
	directory := t.TempDir()
	local, full := filepath.Join(directory, "local"), filepath.Join(directory, "full")
	if err := os.WriteFile(local, []byte("# nameserver 10.0.0.9\nnameserver 127.0.0.53\noptions edns0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("nameserver 192.168.1.1 \nnameserver fe80::1%eth0\nnameserver\nnameserver 1.1.1.1\nnameserver 192.168.1.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, err := nameServers(local, filepath.Join(directory, "absent"), full)
	if err != nil || !slices.Equal(servers, []string{"192.168.1.1", "1.1.1.1"}) {
		t.Errorf("%v, %v", servers, err)
	}
}
