# Manage containers that you already have

Firekeeper finds the containers that you started with Docker, Podman or compose. It can manage them as they are: it starts, stops and restarts the same container, and shows its logs and metrics. It creates no new container and changes no data.

## 1. Find them

```sh
fk discover
```

The page Discovered in the web UI shows the same list.

## 2. Take them over

Name the IDs from the list. The containers of one compose project belong in one stack:

```sh
fk adopt 1f0c5a7be210 93b2d4e81c07
```

The command shows its plan and asks before it changes something. The stack gets the name of the compose project, or of the container. `--stack` sets another one, which can exist already.

Firekeeper switches off the restart policy of each container, because two programs that restart it would fight. From then on, the agent starts the container after a crash and after a restart of the host.

`fk adopt --manifest` prints the [manifest](manifest.md#existing-containers) and changes nothing. You can add a health check, a dependency or a route to it and run `fk apply`.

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
- [`idle`](manifest.md#idle-workloads) and [backups](backup.md) do not work for these containers yet. A stack with backups cannot contain one.
- `fk logs` shows nothing when Podman writes the output of the container to the system journal.
