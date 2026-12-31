# Back up and restore

Firekeeper copies the volumes of a stack every night, encrypts them and keeps them in a place of your choice. It can also save a dump of a database. VMs have no backups yet.

## Review protection

Open Recovery or run `fk recovery`. The report lists visible stacks, workloads, point counts, retention and the last drill. Cluster admins also see the age of the newest encrypted controller snapshot on disk. Check the copies on other hosts with `fk node show NODE`. Keep the recovery key separately.

"Latest point checked" means a service drill succeeded on that exact point. The node is online, the point is at most 48 hours old on the current target and it covers every managed volume. Check the application data and off-host copies separately. A drill cannot prove that external dependencies or a database dump will work. VMs are outside this check.

Choose **Run drill** or use `fk backup check STACK` as an operator. The agent restores temporary copies and starts the services without a network. Open a stack to see results and choose a recovery point. The history shows backup events from the last 100 cluster events, including points that disappear from the reported list after retention or a repository change.

## 1. Choose a place

A place for backups is a **target**. One target can hold the backups of all stacks. An admin of the cluster adds it here or on the page Backups of the web UI.

A backup on the disk of the app does not help when this disk fails. Use another disk, better another host, and best a place outside your home.

**A directory on a node**, such as a USB disk or the disk of another node. Run the following command on that node.

```sh
sudo firekeeper-agent backup-target create /mnt/usb/backups
```

Use the `fk backup target set directory` command the agent prints. Its `--filesystem` value identifies the disk even when another device mounts at the same path.

**S3.** Use an existing bucket. Specify `--region` if your provider requires it and `--prefix home/` to group the backups under one prefix. Enter the secret key at the prompt.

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

For an immediate backup of a protected stack, run `fk backup now notes --wait`. Use `fk backup show notes` to find its ID, size and time.

### Databases

The volume of a database is enough to bring it back. A dump also helps you to move to a new major version of the database:

```yaml
workloads:
  db:
    backup: { dump: [pg_dump, -U, postgres, notes] }
    health: { tcp: 5432 }
```

The command runs in the container and writes the dump to its standard output. Give the database a health check, so that a backup right after a start waits until it is ready. A backup of a stopped database has no dump.

## 3. Check that a backup works

Once a week, right after a backup, the node checks that the app starts from it:

1. It restores the backup into a directory of its own, next to the managed volumes.
2. It starts a copy of each container there. The copies reach each other, but not the internet, your local network or the real app.
3. It waits until each copy is [healthy](manifest.md#health-checks). A container without a health check must run for 10 seconds. A copy that ends starts again up to three times, because an app can start before its database is ready.
4. It deletes the copies and their data.

A copy of a [task](tasks.md) or a VM does not start. A volume that the backup leaves out is empty in the check, as it would be after the loss of the host.

`fk backup show notes` and the web UI show the last check. `fk backup check notes` starts one now. Firekeeper can [send you a message](messages.md) when a check fails.

The check needs free memory for all containers of the stack and free disk space for the whole backup. When the node has too little, it says so and tries again after the next backup. A target in the internet sends the whole backup each time, which can cost money.

When a check fails, restore the backup [into a directory](#get-all-files-or-a-second-copy) and start a second copy of the app to read its logs. An app that needs the internet to start cannot pass. Switch the check off for its stack with `backup: { target: cloud, check: false }`.

## 4. Restore

`fk backup show notes` lists the backups. You can also use `latest`.

### Go back to a backup

```sh
fk backup restore notes latest
```

The app runs until the data is copied, and then stops for a moment. The volumes need free space for a second copy.

The replaced data stays in a hidden directory of each volume. When the app is fine again, delete it:

```sh
fk backup discard notes
```

### Get one file

```sh
fk backup files notes data/photos
fk backup download notes data/photos/cat.jpg
```

The download creates a new file in the current directory. Choose a different name with `--output recovered.jpg` or stream to standard output with `--output -`.

Without a path, `fk backup files notes` shows the volumes, the dumps and the manifest. Both commands use the newest backup. `--backup ID` names another one. In the web UI, open the backups of the stack and click the number of files. The browser downloads files up to 1 GiB, and `fk` has no limit.

Only an admin of the stack can do this. The app does not stop, and the activity log shows each download. The node of the stack must be online, and the stack must still use this target. If not, restore the backup into a directory.

### Get all files or a second copy

Create an empty directory on any node:

```sh
sudo install -d -o firekeeper -m 700 /srv/data/restored
```

Then restore into it from your computer:

```sh
fk backup restore notes latest --node homelab --directory /srv/data/restored
```

| In the directory | Content |
| --- | --- |
| One directory for each volume | The files with their owners |
| `dump_files` | One dump for each workload with `dump` |
| `manifest.yaml` | The manifest of that day, with this node and these directories |

For a second copy of the app, change `name` and the `route` in `manifest.yaml`, and apply the file.

## Move an app after the loss of a host

Before an incident, download the guide in Recovery or print it with `fk recovery --guide` as a cluster admin. Keep it private. It includes host names, roles, encrypted snapshot dates, stacks and the newest known points. It leaves out credentials, directories, endpoints and raw errors. Refresh it after changes.

Use **Plan for a lost host** or `fk recovery --lost homelab` for a read-only rehearsal. Check the listed roles, surviving disks and backups. A ready destination still needs access to the target and enough space. Select a destination in the plan to choose a point. **Extract copy** only writes to an empty directory. It never starts a second live stack. For a rehearsal stop there and inspect the files.

For a permanent loss:

1. Keep the lost host off. If it starts again, it still runs its apps, and you have two copies with different data.
2. If a target was a directory of the lost host, give it a new place with `fk backup target set directory`. When its disk still works, attach the disk to another node. Run `sudo chown -R firekeeper: DIRECTORY` there, and then `backup-target create`.
3. Tell Firekeeper that the host is lost. This works one minute after its last contact:

   ```sh
   fk node remove homelab --lost
   ```

4. Restore the stack [into a directory](#get-all-files-or-a-second-copy) of another node.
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
