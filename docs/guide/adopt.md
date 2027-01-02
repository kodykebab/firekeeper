# Manage containers that you already have

Firekeeper finds the containers that you started with Docker, Podman or compose. It can manage them as they are: it starts, stops and restarts the same container, and shows its logs and metrics. It creates no new container and changes no data.

Later, you can [turn them into normal stacks](#turn-them-into-normal-stacks), with updates, backups and a complete manifest.

## 1. Find them

```sh
fk discover
```

In the web UI, open Nodes and click **Discovered workloads** to see the same list.

### Observe without taking control

Choose **Observe** beside a discovered workload to record metrics and events. The existing runtime still owns its lifecycle and restart policy. For a container, use its ID from `fk discover` to follow the logs.

```sh
fk observe ID
fk logs ID --follow
```

Press Ctrl-C to leave the log stream. Choose **Stop observing** or run `fk unobserve ID` to stop monitoring the workload. Neither action stops the container.

## 2. Review one project

Run `fk discover ID` to check the runtime, service, dependencies, mounts and any reason the container or project cannot move under management. In **Discovered**, expand a name to see the same details. Only a node or cluster administrator can observe or manage containers.

Choose **Review project** or give the ID of one member to the CLI.

```sh
fk adopt --project 1f0c5a7be210
```

The review covers the discovered containers with the same project on one node and runtime. Compare them with your Compose file. Firekeeper cannot see services that never had a container. Dependencies come from Compose labels. Review them again during conversion.

A failed runtime, stale member, missing dependency, incomplete service labels, blocked container or inventory at the 256-workload limit can prevent a project review. Wait for a fresh scan, check the runtime or upgrade an older agent. You can keep observing without changing anything.

## 3. Take them over

For **Manage** on a single container, use its ID without `--project`. You can also select several IDs explicitly. Other containers stay unmanaged.

```sh
fk adopt 1f0c5a7be210 93b2d4e81c07
```

The command shows its plan and asks before it changes something. The stack gets the name of the compose project, or of the container. `--stack` sets another one, which can exist already.

Managing in place needs no data copy or planned outage. It keeps the images, mounts and networks. The controller checks the reviewed project or single container again when it drafts, plans and saves. If a member changes, start with discovery again. An exported manifest or explicit list of IDs is a manual selection without the whole-project check.

Wait for the jobs to finish and check the app before starting the next project. If a request times out, check **Activity** or `fk job`, then refresh discovery and check `fk status`. A lost reply can mean the controller already saved the stack. Do not start conversion on an unconfirmed result.

Firekeeper switches off the restart policy of each container, because two programs that restart it would fight. From then on, the agent starts the container after a crash and after a restart of the host.

`fk adopt --manifest` prints the [manifest](manifest.md#existing-containers) and changes nothing. You can add a health check, a dependency or a route to it and run `fk apply`.

## Turn them into normal stacks

A normal stack has a manifest with every setting, so Firekeeper can back it up, update it and move it to another node.

```sh
fk convert shop
```

A cluster administrator can choose **Convert containers** on the stack page or use the CLI. Review the new manifest, changes in behavior and the names of the [secrets](manifest.md#secrets) that Firekeeper will create. Use `fk convert shop --manifest` for a read-only plan.

Check the following before you confirm.

- **Storage.** Check every writable mount against the original. The agent checks bind directories and looks up named volumes. The plan lists the volumes to back up and their allocated source space when every size is available. An inaccessible mount point or a slow scan can leave the size unknown. Check free space at the target. Compression, sparse files and repository overhead affect the space needed.
- **Time.** Allow for the backup, graceful shutdown and startup checks. Writers can pause during backup. The plan shows the freeze limit and the startup timeout. These limits do not predict total downtime. A lost connection can delay confirmation.
- **Health.** Wait for a fresh result from the current containers. Check which new services lack a health check and decide how to test them.

After confirmation, Firekeeper follows these steps.

1. Firekeeper backs up the selected volumes, if any. The old containers still run.
2. The old containers stop.
3. New containers start, with the same image and the same data.

The old containers start again when the backup fails, when one of them does not stop, or when a new one does not become healthy. The data is not copied back, so what the new containers wrote stays.

Firekeeper changes the whole stack at once, and nobody else can change it in the meantime. A stack that writes to a volume needs a [backup target](backup.md). With more than one, choose it with `--backup`.

### Follow the result

Run `fk convert shop --status` to see the last conversion and current workload states without starting another change. In the web UI, return to the stack. After an interruption, check the result before retrying. A successful conversion records what happened at the switch. Check current health and test the app before converting another stack.

### Check the plan

Firekeeper cannot see if an app does its work. Without a health check, it only sees that the container still runs after 20 seconds. Therefore:

- Add a health check first. Run `fk export shop > shop.yaml`, add [`health`](manifest.md#health-checks), and apply the file.
- Read the names. In a normal stack, containers find each other by the name of their workload. When the plan says that an old name is gone, change the addresses that use it.
- Set `lan: true` for an app that needs other devices in your local network, such as a media server that looks for players.
- Look for a password that is still readable in the manifest, such as in `args`.
- Check the memory limits. A container that had none gets 512 MiB, or twice the most that it used.

To change the manifest, save it, edit it, and use the file:

```sh
fk convert shop --manifest > shop.yaml
fk convert shop -f shop.yaml
```

You can leave out a large volume with `backup.exclude`, or allow more time with `backup.freeze_limit`, because the containers are frozen during the copy. Keep the same images and writable mounts. Firekeeper checks the plan and reads the mounts again before starting. The runtime volume name or the directory and filesystem UUID must match at each container path. You can rename the volume in the manifest if it still uses the same storage. Make storage changes separately.

### Go back

The old containers stay on the host, stopped. As long as they exist, you can go back:

```sh
fk convert shop --undo
```

They continue with the present data. This is not possible after an update of an app, because the old version could not read the new data.

Save the new manifest with `fk export shop`. Keep the old containers while you need undo. Preserve any files outside the mounted volumes before you retire them. Disable the old Compose deployment so it cannot start another writer. If somebody starts an old container, the new one stops with the reason `REPLACED_RUNS`, so that two containers never write to the same data.

Do not run `docker compose down --volumes`. The new containers still use these volumes.

### What cannot change

The plan names each reason. These are the most common ones:

- The container has rights that Firekeeper never gives, such as the network of the host, devices, `privileged`, or the socket of the runtime.
- Its image was built on the host. [Deploy the app](deploy.md) instead.
- The user of the agent cannot open a directory. Give it the right to pass each closed directory on the way, for example with `sudo setfacl -m u:firekeeper:x /srv/private`.
- The stack has a VM. Put the containers into a stack of their own.

Upgrade the agent before conversion. Older agents cannot confirm all writable mounts. A writable file or temporary filesystem that cannot keep its original mount blocks conversion.

A read-only mounted file with at most 64 KiB becomes a secret. The container then has a copy, and a change of the file on the host does not reach it.

## Give them back

```sh
fk rm shop
```

Firekeeper restores the restart policy and forgets the container. The container continues to run, or stays stopped.

## When another tool changes the container

`docker compose up` can delete a container and create a new one. The new one has another ID, so Firekeeper does not touch it, and the workload is blocked with `CONTAINER_MISSING`. Run `fk rm` for the workload, and take over the new container.

Do not stop these containers with `docker compose stop` any more, because the agent starts them again. Use `fk stop`.

## Limits

- Firekeeper cannot manage a container that systemd starts, that runs in a cluster of another tool, or that the runtime deletes when it stops (`--rm`). `fk discover ID` shows the reason.
- The container must run in the runtime that the agent uses, such as the rootless Podman of the user `firekeeper`. Other runtimes stay visible, but not manageable.
- Podman needs version 5 to change a restart policy. An older one works only for containers without a restart policy.
- [`idle`](manifest.md#idle-workloads), [backups](backup.md) and moves work only after the [change to a normal stack](#turn-them-into-normal-stacks).
- `fk logs` shows nothing when Podman writes the output of the container to the system journal.
