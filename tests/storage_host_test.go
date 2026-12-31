package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestHostStorage(t *testing.T) {
	h := newHost(t)
	root := h.directoryFor("fast")
	id, err := volume.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	h.kill()
	config, err := os.OpenFile(h.directory+".yaml", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(config, "locations:\n  cache: { directory: %q, filesystem: %q, class: fast }\n", root, id)
	if closeErr := config.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	h.start()
	storage := func() *pb.NodeStorage {
		result, err := h.admin.metrics().ListStorage(t.Context(), connect.NewRequest(&pb.ListStorageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg.Nodes[0]
	}
	h.waitFor("agent advertises both locations", func() bool { return len(storage().Locations) == 2 })
	h.applyWorkloads("placement: {location: cache}\nvolumes:\n  data: {}\n", shell("web", "dd if=/dev/zero of=/data/note bs=1024 count=64 && exec sleep 600", ", mounts: [{ volume: data, path: /data }]"))
	h.waitLonger("container writes the named volume", func() bool {
		info, err := os.Stat(filepath.Join(root, h.name, "data", "note"))
		return err == nil && info.Size() == 65536
	})
	h.kill()
	h.start()
	h.waitFor("agent measures the same volume after restart", func() bool {
		node := storage()
		return node.Fresh && len(node.Mounts) > 0 && len(node.Volumes) == 1 && node.Volumes[0].GetAllocatedBytes() >= 65536
	})
}
