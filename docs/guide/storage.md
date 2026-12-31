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

## Name a location

The agent calls its usual volume directory `default`. Add up to 16 separate roots to `/etc/firekeeper/agent.yaml`. Use existing directories owned by the agent user. Keep them outside the state directory and other roots. Use a dedicated mount for each disk.

1. Check the mount and its UUID with `findmnt -T /srv/ssd -o TARGET,UUID`.
2. Replace the UUID below with that value. Add the settings to the existing file.
3. Restart the agent and check `fk storage`. A missing, read-only or mismatched location stays out of the list.

```yaml
storage_class: general
locations:
  cache:
    directory: /srv/ssd/firekeeper
    filesystem: 8d4cdc54-710e-4f4a-9b60-1e9d9c302f78
    class: fast
```

Leave out `storage_class` or a location's `class` for detection. A nonrotating device suggests `fast`. A rotating disk suggests `general`. Use `archival` for a disk you choose for cold data. Set the class yourself for virtual disks or unknown media.

Free space belongs to the mount. Two locations on one filesystem share that space. Choose a location on a different disk if the forecast shows little time left.

## Choose storage for a stack

Add this to a [stack manifest](manifest.md). Review the choice with `fk diff -f stack.yaml` or the manifest editor before applying.

```yaml
placement:
  storage: fast
volumes:
  data: {}
```

A matching class counts as one placement preference. On each host, Firekeeper tries a matching default first, then matching names in alphabetical order. It falls back to the default when no class matches. Without a preference, the default still wins.

Use `placement: { location: cache }` to require that name for new managed volumes and move destinations. A name takes precedence over the class. Prefer an explicit name when recreating a removed stack. Check **Storage** first for a retained directory.

Existing volume paths stay fixed. A move copies data through the regular [backup workflow](move.md). Previews use the default root so their cleanup stays separate. External volumes keep their explicit paths.
