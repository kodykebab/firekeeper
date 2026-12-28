# Back up and restore

Firekeeper copies the volumes of a stack every night, encrypts them and keeps them in a place of your choice. It can also save a dump of a database. VMs have no backups yet.

## 1. Choose a place

A place for backups is a **target**. One target can hold the backups of all stacks. An admin of the cluster adds it here or on the page Backups of the web UI.

A backup on the disk of the app does not help when this disk fails. Use another disk, better another host, and best a place outside your home.

**A directory on a node**, such as a USB disk or the disk of another node. Run this on that node, and then the command that it prints:

```sh
sudo firekeeper-agent backup-target create /mnt/usb/backups
```

**S3.** The bucket must exist. The command asks for the secret key:

```sh
fk backup target set s3 cloud --endpoint s3.example.com --bucket my-backups --access-key KEY
```

**SFTP.** Make a key for this purpose alone. The directory must exist on the server:

```sh
ssh-keygen -t ed25519 -N '' -f backup-key
ssh-keyscan -t ed25519 nas.local
fk backup target set sftp nas --host nas.local --user backup --directory /backups \
  --host-key "ssh-ed25519 AAAA..." --key backup-key
```

Compare the host key with the file `/etc/ssh/ssh_host_ed25519_key.pub` of the server.

## 2. Turn backups on

Add the target to the manifest and run `fk apply`. The first backup starts at once, and the containers do not restart:

```yaml
name: notes
node: homelab
backup: { target: cloud }
```

`fk backup` shows each stack with its last backup. A stack with volumes and without backups is `NOT PROTECTED`. Firekeeper can [send you a message](messages.md) when a backup fails. The [manifest reference](manifest.md#backups) has the time, the number of backups and the volumes to leave out.

The app continues to run during the copy. Firekeeper freezes it only for the last changes, usually for less than a few seconds, so the files are the state of one moment. Visitors of a [route](routes.md) wait during this time.

### Databases

The volume of a database is enough to bring it back. A dump also helps you to move to a new major version of the database:

```yaml
workloads:
  db:
    backup: { dump: [pg_dump, -U, postgres, notes] }
    health: { tcp: 5432 }
```

The command runs in the container and writes the dump to its standard output. Give the database a health check, so that a backup right after a start waits until it is ready. A backup of a stopped database has no dump.

## 3. Restore

`fk backup show notes` lists the backups. You can also use `latest`.

### Go back to a backup

```sh
fk backup restore notes latest --wait
```

The app runs until the data is copied, and then stops for a moment. The volumes need free space for a second copy.

The replaced data stays in a hidden directory of each volume. When the app is fine again, delete it:

```sh
fk backup discard notes
```

### Get files or a second copy

Create an empty directory on any node:

```sh
sudo install -d -o firekeeper -m 700 /srv/data/restored
```

Then restore into it from your computer:

```sh
fk backup restore notes latest --node homelab --directory /srv/data/restored --wait
```

| In the directory | Content |
| --- | --- |
| One directory for each volume | The files with their owners |
| `dump_files` | One dump for each workload with `dump` |
| `manifest.yaml` | The manifest of that day, with this node and these directories |

For a second copy of the app, change `name` and the `route` in `manifest.yaml`, and apply the file.

## Move an app after the loss of a host

1. Keep the lost host off. If it starts again, it still runs its apps, and you have two copies with different data.
2. If a target was a directory of the lost host, give it a new place with `fk backup target set directory`. When its disk still works, attach the disk to another node. Run `sudo chown -R firekeeper: DIRECTORY` there, and then `backup-target create`.
3. Tell Firekeeper that the host is lost. This works one minute after its last contact:

   ```sh
   fk node remove homelab --lost
   ```

4. Restore the stack [into a directory](#get-files-or-a-second-copy) of another node.
5. Copy `manifest.yaml` to your computer, check it and run `fk apply -f manifest.yaml`.

## After the loss of everything

You need the recovery key that `fk init` showed, and a target that still exists. Firekeeper also puts an encrypted snapshot of the controller there with each backup. It contains the list of the backups and their keys.

1. Find the file in the target. It is in the directory of any stack, for example `notes-k3v9x2ab/firekeeper-snapshot`. In a directory or on an SFTP server, the name ends with `.f`. Take the newest one.
2. [Restore the controller](restore.md#3-restore) with this file.
3. Join a new node, and move each app as [after the loss of a host](#move-an-app-after-the-loss-of-a-host).

## Limits

- Backups keep files, directories, symbolic links, owners and modes. They do not keep extended attributes, ACLs, sockets, pipes and devices. A hard link becomes a file of its own.
- An app can keep data outside its volumes, in the container itself. Such data is not in a backup.
- `fk backup target rm` also forgets the keys of the backups there. Nobody can read them after that.

Try a restore into a directory once before you need it.
