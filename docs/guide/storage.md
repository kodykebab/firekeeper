# Inspect storage

Run `fk storage` or open **Storage**. Use **View history** for the disk charts on a node. A node grant lets you see that host. A stack grant alone does not.

Agents report up to 64 disks and the first mount of up to 16 local devices. Loop devices and network shares stay out of the list. A disk can serve several mounts. Do not add disk and filesystem capacities together.

The kernel reports rotation and device state where available. A virtual disk can report solid-state storage. Device state does not predict hardware failures.

Free space counts blocks available to an ordinary user. Read-only mounts cannot accept new data. A dash or **Unknown** means the agent lacks a reading.

After 72 hourly readings in a week, Firekeeper compares the first and last 24 readings. Negative growth means more space became available. The forecast uses current free space and rounds up to whole days. It needs recent history, stable capacity and growth of at least 1% per week. History follows the mount path. A replacement of equal size can share its history.

If inventory goes stale, check the node connection. Older agents can report metrics without a disk list. [Upgrade the agent](upgrade.md) after the controller.

## Find what uses space

Read the stack total first. Each app includes every volume it mounts. Shared volumes count once in the stack total. An incomplete total shows a lower bound or **Unknown**.

The agent samples up to 16 directories each minute from the first 128 managed directory records. A full pass usually takes eight minutes or less. Readings expire after 15 minutes. The agent counts allocated blocks and counts hard links once per volume. It skips previews and external volumes.

The scan stops at 50,000 entries, 64 levels, another device or 100 milliseconds per directory. A stopped scan or a permission error leaves the size unknown. The agent never follows links inside the volume. Growth uses hourly averages by directory. Reuse of a path can carry its history forward.

## Check protection

Open the backup link for a volume. Check the newest recovery point, its date and its verification result. A backup on the same host can fail with the original. [Set up a backup target](backup.md) on a different host.

A move can leave data on the previous host. The controller keeps the last move record. The agent also remembers directories after stack removal. An unreferenced record does not prove a directory still exists or that its data is safe to discard. Storage never removes it.
