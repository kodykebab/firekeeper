package observe

import "testing"

func TestStorageInventory(t *testing.T) {
	s, root := newSampler(t)
	write(t, root, map[string]string{
		"/sys/block/sda/queue/rotational": "0\n", "/sys/block/sda/size": "2048\n", "/sys/block/sda/device/state": "running\n",
		"/sys/block/sda/sda1/partition": "1", "/data set/file": "",
		"/proc/mounts": "/dev/sda1 /data\\040set ext4 ro,nodev 0 0\n/dev/mapper/v /gone btrfs rw 0 0\ntmpfs /run tmpfs rw 0 0\n",
	})
	var inventory Inventory
	s.host.storage(&inventory)
	if len(inventory.Devices) != 1 || inventory.Devices[0] != (Device{"sda", "solid-state", "running", 1 << 20}) {
		t.Fatal(inventory.Devices)
	}
	if len(inventory.Mounts) != 2 {
		t.Fatal(inventory.Mounts)
	}
	m := inventory.Mounts[0]
	if m.Directory != "/data set" || m.Device != "sda" || !m.ReadOnly || m.TotalBytes == 0 || inventory.Mounts[1].TotalBytes != 0 || inventory.Mounts[1].Device != "" {
		t.Fatal(inventory.Mounts)
	}
}
