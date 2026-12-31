# Install apps and databases

The catalog has apps that work without a manifest of your own. Firekeeper creates their storage, makes their passwords and checks their health. The page Apps in the web UI does the same as the commands here.

```sh
fk app list
fk app install memos --node homelab --host memos.local --backup nas
```

| Flag | Meaning |
| --- | --- |
| `--node` | The node that runs the app. Without it, [Firekeeper chooses one](manifest.md#automatic-choice-of-the-node), and an existing stack keeps its node |
| `--stack` | The name of a new or an existing stack. Without it, the stack has the name of the app |
| `--host` | The [address for the browser](routes.md). Without it, `fk forward` opens the app |
| `--backup` | The [target](backup.md) for a backup every night |
| `--manifest` | Prints the manifest and changes nothing |

`fk` prints new passwords once. It saves them as secrets, which nobody can read again. An app that you remove and install again under the same name finds its old data and its old passwords.

An app from the catalog is an ordinary stack. `fk export` shows its manifest, and you can change it with `fk apply`.

## Browse the built-in catalog

Use `fk app list` for the versions in your installation. Choose **Apps** to filter by name, category, memory limit or managed volumes. Expand **Requirements** to review access, storage and related apps. The memory figure adds the container limits. Allow space for your files and backups. The bundled images cover Linux amd64 and arm64. Community images need separate checks.

```sh
fk app list --category media --max-memory-mib 512
fk app list --search music
fk app show navidrome
fk app install navidrome --manifest
```

In the installation dialog, choose **Preview manifest** to inspect the exact images, secret names and mounts before installing. A draft creates no secrets or workloads. Related apps install separately.

| Purpose | Apps |
| --- | --- |
| Notes, reading and bookmarks | Memos, FreshRSS, Miniflux, linkding |
| Listening and streaming | Navidrome, Audiobookshelf, Jellyfin |
| Personal files and sharing | Nextcloud, flatnotes, PrivateBin |
| Budgeting, cooking and knowledge | Actual Budget, Mealie, SilverBullet |
| Monitoring and dashboards | Beszel Hub, Prometheus, Homepage, Gotify |
| Browser tools | IT-Tools, OpenSpeedTest, code-server |
| Development and automation | Memcached, Meilisearch, Distribution Registry, n8n |
| Projects and code | Gitea, Opengist, Kanboard, Vikunja |
| Monitoring and alerts | Grafana, Uptime Kuma, changedetection.io, ntfy |
| Databases and administration | PostgreSQL, MySQL, MariaDB, Redis (Valkey), Adminer |
| Automation, documents and passwords | Node-RED, Stirling PDF, Vaultwarden |

Set up the first administrator on a private address. Choose enough space for both your library and its backups. The media apps start with empty managed folders. Use `/music` for Navidrome, `/media` for Jellyfin and `/audiobooks` and `/podcasts` for Audiobookshelf. Jellyfin uses software transcoding.

Use HTTPS for Actual Budget. Beszel installs the hub only. Pair its agents separately. Prometheus starts with a self-monitoring target. Homepage needs a browser address. Keep editable dashboards and wikis private. [Connect Gotify to Firekeeper](messages.md) to receive alerts.

Install Memcached, Meilisearch and the registry in the same stack as the client that needs them. Memcached and the registry have no login. Keep them private. A cache loses its contents on restart. Use HTTPS for code-server and n8n and keep their credentials private.

## Add a database to your app

Firekeeper creates the database next to your app, makes its password and restarts the app once:

```sh
fk database add shop/web postgres
```

| Database | Variable with the address |
| --- | --- |
| `postgres` | `DATABASE_URL`, such as `postgresql://app:PASSWORD@postgres:5432/app?sslmode=disable` |
| `redis` | `REDIS_URL`, such as `redis://default:PASSWORD@redis:6379/0`. The server is Valkey, the free version of Redis. |

In the web UI, choose **Add database** in **Variables** on the page of the app. The form for a [new app](deploy.md#deploy-from-github) has the same choice.

- The address is a [secret](manifest.md#secrets), and the app starts only after the database is healthy.
- The first [backup target](backup.md) gets a backup of the database every night. `--backup NAME` chooses another one, and `--no-backup` creates none. A stack with backups keeps its target.
- A second app of the same stack gets the same database.
- Only an admin of the cluster can add a database, because it creates secrets.
- A manifest in a file does not know the new variable. Run `fk export shop` for a manifest that has it.
- A [preview](deploy.md#preview-a-pull-request) gets an empty database of its own. Set its secrets yourself, with the same password in both.

### Another database

The catalog also has MySQL and MariaDB. Install one into the stack of your app, and set the variables yourself:

```sh
fk app install mysql --stack shop
```

The app connects to the host `mysql` and gets the password from the secret `shop-mysql-password`:

```yaml
env:
  DATABASE_HOST: mysql
  DATABASE_PASSWORD: { secret: shop-mysql-password }
```

Each backup of a stack with PostgreSQL, MySQL or MariaDB also contains a [dump](backup.md).

## Update

Open **Updates** to see catalog releases, previous attempts and registry images. As a stack admin, choose **Check** beside an image. This sends the repository name to Docker Hub or GitHub Container Registry. A check changes no containers.

```sh
fk app check memos
fk app check shop web
```

Checks use public repositories and stable numeric tags. They preserve the prefix, number of version components and supported suffix, such as `-alpine`. A check looks at up to 10,000 tags and tests the three newest matches for Linux on your node's architecture. It requires a multi-platform index and pins its digest. The listed platform does not guarantee application or data compatibility. Read the release information before upgrading.

A new version of Firekeeper can also bring new catalog versions. GitHub builds and preview stacks keep their own deployment policies.

```sh
fk app updates
fk app update memos
```

Choose **Update** to confirm the reviewed images. A catalog offer takes priority when the same workload has a bundled update. For a registry offer, use the name with the `@` prefix from `fk app updates`. The controller rechecks the revision and pinned digest. Image-only upgrades preserve the existing configuration and permissions. Use `--accept-major` after reviewing a major release.

```sh
fk app update shop @web
```

An update of a stack with a backup target has these steps.

1. Firekeeper backs up the stack. If the backup fails, nothing changes.
2. The new version starts. It has five minutes to become healthy, because it often changes its data first.
3. If it crashes or stays unhealthy, the old version and the data from the backup come back.

A restore keeps the data that it replaces, as [the backup guide](backup.md) explains.

A stack with storage and without backups needs `--without-backup`. Its data cannot come back.

`fk app updates` marks no major version of a database, because a new PostgreSQL cannot read the files of an old one. Move the data with a dump instead.

### Review several updates

Choose **Updates**, select the applications and choose **Review selected**. In the CLI, use the names in `fk app updates`.

```sh
fk app batch shop/@web notes/memos
```

Choose up to 16 different stacks. Review major versions, new permissions, failed attempts and unprotected data separately. Add `--at` and `--until` for a shared window. Firekeeper sends approvals in order and stops on a request error. Accepted updates run independently. Check the state of each stack before trying again.

The page shows update events from the latest 100 activity entries. Use [channel filters](messages.md) for update alerts.

### Schedule a maintenance window

In **Updates**, review one update and select **Schedule a maintenance window**. Enter the start and end in local time. The CLI uses timestamps with a time zone.

```sh
fk app update shop @web --at 2030-01-15T02:00:00Z --until 2030-01-15T03:00:00Z
fk app updates
fk app cancel shop
```

Firekeeper saves one approval per stack. Choose **Cancel schedule** before work starts. Major versions require immediate review. Stacks with volumes require a successful backup before a scheduled deployment.

The controller resumes pending work after restart. It waits for an online node outside maintenance and checks the approving device, node, architecture and stack revision. If these change, review a new update. Allow enough time for the backup. The controller must request the image change before the window ends. Pulls, health checks and recovery can finish later.

## What an app may do

An app of the catalog of Firekeeper cannot connect to other devices in your local network, and it is not public. Its [manifest](manifest.md#network) can allow the first with `lan: true`, and [make it public](routes.md#open-an-app-to-the-internet). Each image has a fixed digest, so its content cannot change without an update.

## Add another catalog

Other people can keep catalogs too. Add one with the address of its archive:

```sh
fk app catalog set friends https://git.example.com/friends/apps/archive/main.tar.gz
fk app install friends/wiki --node homelab
```

Nobody checks these apps, so add a catalog only if you trust its author. Each app can reach the internet and the other containers of its stack. If it asks for a secret that exists already, Firekeeper tells you before the installation.

An app can ask for two more rights:

- A connection to your local network, which includes the node, your other devices and other stacks.
- An open port of the node.

`fk` and the web UI ask you about each one before the installation. In a script, `--agree-rights` agrees to all of them, and `--yes` alone does not. When a new version asks for more, the old version runs until you agree and [update](#update) it. An update also asks again for a right that you took out of the manifest.

Firekeeper refuses a whole catalog when one of its apps asks for anything else, such as a public address, an SSH server or a directory of the node.

The controller downloads each catalog once a day. A new version changes nothing until you [update](#update) the app. A catalog cannot update an app that belongs to the catalog of Firekeeper. When a download fails, the older apps stay, and `fk app catalog list` shows the reason.

Run `fk app catalog refresh friends` to fetch the latest list now. Use `fk app catalog rm friends` to stop following the catalog. Installed apps stay in place.

### Make a catalog

A catalog is a `.tar.gz` archive with one file `apps/NAME.yaml` for each app. The archive of a Git repository works as it is. The address must start with `https://` and work without a login.

```yaml
title: Wiki
description: Pages that everyone at home can edit.
homepage: https://wiki.example.com
version: "1.2.0"
page: { workload: wiki, port: 8080 }
notes: The first account is the admin.
stack:
  volumes:
    wiki-data: {}
  workloads:
    wiki:
      container:
        image: docker.io/example/wiki:1.2.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
        memory: 256Mi
        env:
          WIKI_URL: http://${host}/
          WIKI_PASSWORD: { secret: admin-password }
        mounts:
          - { volume: wiki-data, path: /data }
      health: { http: { port: 8080, path: /healthz } }
```

| Key | Meaning |
| --- | --- |
| `page` | What a browser opens. Leave it out for a database |
| `notes` | What the user must know after the installation. Optional |
| `stack` | The keys `volumes` and `workloads` of a [manifest](manifest.md) |
| `${host}` | The address that the user gives the app. An app with it needs an address |

The rules for each app:

- The name of each workload and each volume is the name of the app, or starts with it and a hyphen.
- An image has its server, a tag with the version, and a digest.
- Each workload has a health check, unless it is a [task](tasks.md).
- A secret gets the name of the stack in front, and Firekeeper makes its value.
- `lan: true` and `ports` ask the user for a right, so use them only when the app does not work without them.
- A file has up to 64 KiB, and a catalog has up to 200 apps.
