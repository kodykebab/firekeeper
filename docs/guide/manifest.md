# Manifest reference

A manifest describes one stack. A file can hold several manifests, with `---` between them. Firekeeper rejects unknown keys, duplicate keys and wrong units.

The [JSON Schema](../../internal/manifest/schema.json) covers the same format. An editor can use it for completion.

## Stack

| Key | Required | Meaning |
| --- | --- | --- |
| `apiVersion` | Yes | `firekeeper/v1` |
| `kind` | Yes | `Stack` |
| `name` | Yes | 1 to 32 lowercase letters, digits or hyphens |
| `node` | No | The node that runs the stack. Without it, [Firekeeper chooses one](#automatic-choice-of-the-node). Only [`fk move`](move.md) changes it later. |
| `placement` | No | [Strategy, labels and stack preferences](resources.md#placement-rules) |
| `volumes` | No | Directories on the node, by name |
| `backup` | No | [A copy of the volumes](#backups) every night |
| `links` | No | [Names for workloads of other stacks](#links) |
| `previews` | No | How many open pull requests get [a copy of the stack](deploy.md#preview-a-pull-request) |
| `replace_on_unreachable` | No | `true` starts the stack on [another node](move.md#after-the-loss-of-a-host) when its host is lost |
| `workloads` | Yes | Containers and VMs, by name |

### Automatic choice of the node

Leave out `node`, and Firekeeper chooses one for a new stack. `fk diff` and `fk apply` show the node and the reason. An existing stack stays on its node.

Only a node that is online, or that Firekeeper let sleep, can get the stack. It must have enough memory and free ports, and libvirt for a new VM. Among these, Firekeeper prefers in this order:

1. A node with room on its disks. Less than 10% or 10 GB free is too little, and so is a disk that is full within a week. Only the disk of the system and the one of the volumes count.
2. A host that never sleeps, for a stack that runs all the time. The stack would keep a [sleeping host](host-sleep.md) awake.
3. A node that does not keep the backups of the stack
4. A host that is awake now
5. The most [placement preferences](resources.md#placement-rules) met, then the chosen strategy
6. The node with the most free memory after all limits
7. The first node in alphabetical order when the other factors tie

Firekeeper does not check which processors an image supports. It warns when your nodes have different ones.

A stack needs `node` when it has a volume with a `directory`, an existing container or an existing VM.

Workloads that you remove from the manifest continue to run, and the stack keeps their volumes. Only `fk rm` removes them.

## Volumes

`data: {}` is enough. The agent then creates the directory `STACK/VOLUME` in `/var/lib/firekeeper-volumes` on the node. The key `volumes` in `/etc/firekeeper/agent.yaml` names another place, which must belong to the user `firekeeper`. A new stack with the same names and location finds the old data again. [Name additional locations or prefer a storage class](storage.md#name-a-location).

To choose the directory yourself, set both keys:

| Key | Meaning |
| --- | --- |
| `directory` | An absolute path on the node |
| `filesystem` | The UUID of the filesystem that holds the directory |

`sudo firekeeper-agent volume create DIRECTORY` creates the directory on the node and prints both values.

A workload does not start when the filesystem is absent or its directory has disappeared. This protects your data when a disk is not mounted.

A volume needs a disk filesystem with a UUID. NFS, tmpfs and ZFS do not work in v0.1.

`data: { existing: shop_data }` uses a volume that Docker or Podman already has. [`fk convert`](adopt.md#turn-them-into-normal-stacks) writes this line. A workload does not start when the runtime has no volume with this name.

## Backups

`backup` of the stack copies its volumes to a [target](backup.md). A change of it restarts nothing.

| Key | Default | Meaning |
| --- | --- | --- |
| `target` | Required | The name of a target from `fk backup target list` |
| `at` | `"03:00"` | The local time of the node, in quotes |
| `keep` | `{ daily: 7, weekly: 4, monthly: 6 }` | How many backups stay. All backups of the last 24 hours stay too. |
| `exclude` | None | Volumes to leave out, such as `[media]` |
| `freeze_limit` | `10m` | The backup fails when the app would be frozen for longer. |
| `check` | `true` | [Try the newest backup](backup.md#3-check-that-a-backup-works) once a week |

A backup that the node missed while it was off starts after its boot. A failed one starts again after an hour.

## Workloads

A workload has either `container` or `vm`.

| Key | Default | Meaning |
| --- | --- | --- |
| `container` | | [A container](#containers) |
| `vm` | | [A VM](vms.md) |
| `health` | None | [A health check](#health-checks) |
| `on_unhealthy` | `none` | `restart` restarts an unhealthy container. It needs a health check. |
| `depends_on` | None | Other workloads of the stack, such as `{ db: healthy }`. The condition is `started` or `healthy`. |
| `state` | | `running` or `stopped`. Without it, a new workload starts, and an existing one keeps its state. |
| `stop_timeout` | `30s`, or `120s` for a VM | How long a graceful stop may take. A VM gets the shutdown request every 10 seconds until then. Firekeeper never forces the stop after it. |
| `idle` | None | [Sleep when nobody uses the workload](#idle-workloads) |
| `task` | None | `{ schedule: "30 3 * * *", timeout: 1h }` [runs the container at set times](tasks.md) instead of all the time. |
| `calls` | None | `[{ path: /cleanup, schedule: "30 3 * * *" }]` [sends a request to the workload at set times](tasks.md#call-an-app-that-already-runs). |
| `route` | None | `{ host: notes.local, port: 8080 }` gives the workload an [address for the browser](routes.md). `public_port` or `public_host` [opens it to the internet](routes.md#open-an-app-to-the-internet). |
| `backup` | None | `{ dump: [pg_dump, -U, postgres, app] }` saves the output of a command in each [backup](backup.md#databases). |
| `ssh` | None | `{ user: dev, port: 22 }` allows `fk ssh`. The default port is 22. |

A dependency only controls the order of the start. When it fails later, the workloads that need it continue.

## Containers

| Key | Default | Meaning |
| --- | --- | --- |
| `existing` | | [A container of another tool](#existing-containers), instead of all other keys |
| `image` | | An image with a tag or a digest. A short name means `docker.io`. |
| `build` | | `{ dockerfile: Dockerfile }` runs the image that [`fk deploy`](deploy.md) builds. The path is relative to the directory of the app. `{ buildpacks: true }` builds an app [without a Dockerfile](deploy.md#deploy-without-a-dockerfile), and its `env` has the settings of the build. `github`, `branch` and `directory` name a [repository](deploy.md#deploy-from-github) whose new commits Firekeeper deploys. `before_deploy` gives the [command to run with a new image](deploy.md#run-a-command-before-switching-versions) and its timeout (default `10m`). `wait_for` names the [GitHub workflows or statuses](deploy.md#wait-for-github) that must pass and sets a timeout (default `1h`). `pull_request` replaces `branch` with the number of a pull request. `tests` has the commands that [must succeed before each build](deploy.md#test-each-version-before-the-build), including [pull requests](deploy.md#test-a-pull-request) from the same repository. The tests get an [empty copy](deploy.md#give-the-tests-a-database) of each workload in `databases`. |
| `memory` | Required | A hard limit with a unit: `Ki`, `Mi`, `Gi` or `Ti`. Swap is off. |
| `cpus` | No limit | CPU cores, such as `1.5` |
| `command` | From the image | The program, as a list. It replaces the entry point of the image. |
| `args` | From the image | The arguments, as a list |
| `user` | From the image | The user in the container |
| `init` | `false` | Adds a small init process. Use it for a program that does not handle the stop signal as process 1. |
| `env` | None | [Variables](#variables) with their values, or secrets such as `{ secret: db-password }` |
| `mounts` | None | See below |
| `ports` | None | See below |
| `lan` | | `true` lets an [isolated container](#network) connect to your local network. `false` isolates any other container. |

A container has either `image` or `build`.

A mount has a `path` in the container and either `volume` or `secret`. `read_only: true` protects a volume. A secret is always a read-only file.

A port has these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `container` | Required | The port in the container |
| `host` | Required | The port on the node |
| `bind` | `loopback` | `loopback` opens the port only on the node. `lan` opens it on the private network. |
| `protocol` | `tcp` | `tcp` or `udp` |

Firekeeper looks up an image tag once and keeps that exact image. `fk apply --pull` looks for a newer one.

Firekeeper creates a new container when the configuration changes, and after `fk restart`, `fk retry` or a stop and start. The new container starts without the data that the old one kept outside a volume.

Some images declare a volume of their own for their data. Add a volume to the stack and mount it at that path. Until then, `fk status`, `fk show`, `fk diff` and the UI show a warning with the path. The old data stays on the host in a volume of the runtime, and Firekeeper never deletes it.

### Existing containers

`existing` binds a container that another tool created. [`fk adopt`](adopt.md) writes these lines for you:

```yaml
workloads:
  db:
    container:
      existing: { id: 5d3f0c..., restart: always }
```

| Key | Default | Meaning |
| --- | --- | --- |
| `id` | Required | The full ID of the container, with 64 characters |
| `restart` | Required | The restart policy that the container has now. Firekeeper switches it off and puts it back after `fk rm`. |

The container keeps its own settings, so `lan` is the only other key of `container` that you can use. A route to it needs `lan: true`, because Firekeeper cannot isolate it. `idle` is not possible.

## Network

A container with `build` or `route` is isolated. It reaches the internet and the containers of its own stack. It does not reach the node, other devices in your local network, your VPN or other stacks. `fk show` and the web UI show the block. When one app of a stack is [public](routes.md#open-an-app-to-the-internet), every container of this stack is isolated, such as its database. `lan: false` isolates any other container. Set `lan: true` for a container that needs your local network, such as one that controls lights.

When a stack has an isolated container, each container of the stack finds the others by the name of the workload:

```yaml
workloads:
  db:
    container: { image: postgres:17, memory: 512Mi }
  web:
    container: { image: ghcr.io/example/notes:1.4, memory: 256Mi, env: { DATABASE_HOST: db } }
    route: { host: notes.local, port: 8080 }
    depends_on: { db: started }
```

These connections need no `ports`. An isolated container has no IPv6. It can still ask the name servers of the node.

### Links

A link gives a workload of another stack a name in this stack, also when it runs on another node:

```yaml
name: notes
links:
  shop-db: { workload: shop/postgres, port: 5432 }
workloads:
  web:
    container: { image: ghcr.io/example/notes:1.4, memory: 256Mi, env: { DATABASE_HOST: shop-db } }
```

Each container of the stack then connects to `shop-db:5432`. The other workload needs no `ports`, and an isolated container can use a link too. Between two nodes, the connection is encrypted and uses TCP port 7444 of the other node.

- The link wakes a [sleeping workload](#idle-workloads) and a [sleeping host](host-sleep.md). An open connection keeps the workload awake.
- It follows the workload to another node after a [move](move.md), and works without the controller.
- A change of the links restarts no container. An app that starts for the first time together with its link can need a second attempt to connect.
- A link carries TCP only. The containers of the stack that use it must be ones that Firekeeper created, not VMs or [existing containers](#existing-containers). The other workload can be any of them.
- `fk apply` needs the operator role for the other stack, as `fk forward` does.
- Each link runs one small helper container, which can use up to 64 MiB of memory.

The [weekly check of the backups](backup.md#3-check-that-a-backup-works) starts the apps without their links. Set `check: false` for a stack whose apps do not start without them.

## VMs

`vm` creates a VM from a cloud image, or binds an existing one with `{ domain: UUID }`. [VMs](vms.md) lists the keys.

## Health checks

| Key | Default | Meaning |
| --- | --- | --- |
| `tcp` | | A port that must accept a connection |
| `http` | | `{ port: 8080, path: /healthz }` must answer with a status from 200 to 399 |
| `runtime` | | `true` uses the health check of the image. Only for containers. |
| `interval` | `15s` | The time between two checks |
| `timeout` | `2s` | The longest wait for an answer |
| `failures` | `3` | Failures in a row until the workload is unhealthy |

A health check has exactly one of `tcp`, `http` and `runtime`. The ports are the ports of the workload, not of the node.

With `on_unhealthy: restart`, Firekeeper restarts a container only if it was healthy before. A slow start therefore causes no restart.

## Updates

Each change of a running container creates a new one. What happens to the old one depends on the workload:

- **No volume and no `ports`:** the new container starts next to the old one. The old one stops when the new one is healthy, or after 5 seconds when the workload has no health check. A health check makes this switch safe. If the new container ends, or is not healthy after 2 minutes, the old one stays.
- **A volume or `ports`:** the old container stops first, because two containers must not write to one volume or use one port. The workload has a short downtime.

During a switch, both containers can use their full `memory`.

## Idle workloads

```yaml
idle: { freeze_after: 10m, stop_after: 1h }
```

| Key | What happens | Next use |
| --- | --- | --- |
| `freeze_after` | Firekeeper freezes the container after this time without use. It keeps its memory and uses no CPU. | It continues where it was |
| `stop_after` | Firekeeper stops the container after this time in the freeze. Its memory is free. | The same container starts again |

Each time is at least 10 seconds. `stop_after` is optional and needs `freeze_after`.

The next `fk ssh` or `fk forward` connection or visit through a [route](routes.md) wakes the container. The connection waits for at most 30 seconds.

A workload is in use while a connection through Firekeeper is open, or while an awake workload of the stack depends on it. Firekeeper does not see other use:

- Work inside the container, such as a background job, stops during the sleep. Do not set `idle` for such a container.
- A connection from another container or straight to the address of the container does not wake it. It waits until something else does.

`fk keep-awake STACK/WORKLOAD 2h` keeps the workload awake for work that Firekeeper does not see. It wakes the workload when it sleeps. `0` instead of the time ends this, and 7 days is the longest time.

`fk idle` shows how long each of these workloads slept, how often it woke and how long a wake took. `fk idle --days 30` looks further back, up to 90 days. In the web UI, open Stacks and click **Idle workloads** to see the same table. The newest minutes can be missing.

`idle` needs a container without `ports`, because Firekeeper does not see the connections to a port of the node. The health check pauses during the sleep. A container that is not healthy yet does not sleep.

A stop by `stop_after` is a normal stop. These rules apply to it:

- The app gets the stop signal and has `stop_timeout` to end. An app that ignores the signal continues to run, and the workload shows `STOP_TIMEOUT`. `init: true` helps most of these apps. On minimal Podman hosts, install `catatonit` if Podman reports that it cannot find the init binary.
- Files that are not on a volume stay, because the container stays. `docker container prune` deletes a stopped container, and Firekeeper then creates a new one at once.
- A workload that others depend on stops only after them. If one of them has no `stop_after`, it stays frozen.

A frozen container stays frozen when the agent stops. `docker unpause` or `podman unpause` wakes it by hand.

## Variables

You can change the environment variables of a container without its manifest, in **Variables** on the page of the workload or with `fk env`:

```sh
fk env list shop/web
fk env set shop/web LOG_LEVEL=debug REGION=eu
fk env set shop/web STRIPE_KEY       # asks for the value and saves it as a secret
fk env rm shop/web REGION
fk env import shop/web .env
```

The web UI collects your changes, and **Save and restart** applies all of them with one restart. `fk env import` and **Paste .env** read the format of Compose. A name such as `DB_PASSWORD` becomes a secret, and `--plain NAME` keeps it readable.

- **The manifest wins.** A file does not know what you changed here, so the next `fk apply` takes it back. `fk diff` and **Show plan** name each variable that the file adds, changes or removes. `fk export` writes a manifest with the present variables.
- An admin of the stack can change plain variables. Only an admin of the cluster can save a secret.
- A new value for a variable that is a secret already goes into the same secret. Other workloads that use this secret get the value at their next restart.
- A removed variable leaves its secret behind. `fk secret rm NAME` deletes it.
- A [preview](deploy.md#preview-a-pull-request) gets its variables from its stack. An [existing container](#existing-containers) keeps its own.

## Secrets

`fk secret set NAME` reads the value from standard input. A manifest contains only the name. A new value does not restart a workload. `fk status` shows which workloads need a restart.

## Example

```yaml
apiVersion: firekeeper/v1
kind: Stack
name: notes
node: homelab
volumes:
  notes-db:
    directory: /srv/firekeeper/notes-db
    filesystem: 3f1c0b52-6a1e-4a6e-9f0e-0d9c5f1b7a11
workloads:
  db:
    container:
      image: docker.io/library/postgres:17
      memory: 512Mi
      env:
        POSTGRES_PASSWORD: { secret: notes-db-password }
      mounts:
        - { volume: notes-db, path: /var/lib/postgresql/data }
    health: { tcp: 5432 }
  web:
    container:
      image: ghcr.io/example/notes:1.4
      memory: 256Mi
      cpus: 1.0
      ports:
        - { container: 8080, host: 8080, bind: lan }
    health: { http: { port: 8080, path: /healthz } }
    on_unhealthy: restart
    depends_on: { db: healthy }
```
