# Inspect storage

Run `fk storage` or open **Storage**. Use **View history** for the disk charts on a node. A node grant lets you see that host. A stack grant alone does not.

Agents report up to 64 disks and the first mount of up to 16 local devices. Loop devices and network shares stay out of the list. A disk can serve several mounts. Do not add disk and filesystem capacities together.

The kernel reports rotation and device state where available. A virtual disk can report solid-state storage. Device state does not predict hardware failures.

Free space counts blocks available to an ordinary user. Read-only mounts cannot accept new data. A dash or **Unknown** means the agent lacks a reading.

After 72 hourly readings in a week, Firekeeper compares the first and last 24 readings. Negative growth means more space became available. The forecast uses current free space and rounds up to whole days. It needs recent history, stable capacity and growth of at least 1% per week. History follows the mount path. A replacement of equal size can share its history.

If inventory goes stale, check the node connection. Older agents can report metrics without a disk list. [Upgrade the agent](upgrade.md) after the controller.
