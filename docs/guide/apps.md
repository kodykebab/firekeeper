# Install apps and databases

The catalog has apps that work without a manifest of your own. Firekeeper creates their storage, makes their passwords and checks their health. The page Apps in the web UI does the same as the commands here.

```sh
fk app list
fk app install memos --node homelab --host memos.local --backup nas
```

| Flag | Meaning |
| --- | --- |
| `--node` | The node that runs the app. An existing stack has one already |
| `--stack` | The name of a new or an existing stack. Without it, the stack has the name of the app |
| `--host` | The [address for the browser](routes.md). Without it, `fk forward` opens the app |
| `--backup` | The [target](backup.md) for a backup every night |
| `--manifest` | Prints the manifest and changes nothing |

`fk` prints new passwords once. It saves them as secrets, which nobody can read again. An app that you remove and install again under the same name finds its old data and its old passwords.

An app from the catalog is an ordinary stack. `fk export` shows its manifest, and you can change it with `fk apply`.

## Add a database to your app

Install the database into the stack of your app:

```sh
fk app install postgres --stack shop
```

Your app then connects to the host `postgres` and gets the password from the secret `shop-postgres-password`:

```yaml
env:
  DATABASE_HOST: postgres
  DATABASE_PASSWORD: { secret: shop-postgres-password }
```

The catalog has PostgreSQL, MySQL, MariaDB and Valkey, which is the free version of Redis. Each backup of the first three also contains a [dump](backup.md).

## Update

A new version of Firekeeper brings new versions of the apps. Nothing updates by itself.

```sh
fk app updates
fk app update memos
```

An update has these steps:

1. Firekeeper backs up the stack. If the backup fails, nothing changes.
2. The new version starts. It has five minutes to become healthy, because it often changes its data first.
3. If it crashes or stays unhealthy, the old version and the data from the backup come back.

A restore keeps the data that it replaces, as [the backup guide](backup.md) explains.

A stack with storage and without backups needs `--without-backup`. Its data cannot come back.

`fk app updates` marks no major version of a database, because a new PostgreSQL cannot read the files of an old one. Move the data with a dump instead.

## What an app may do

An app of the catalog cannot connect to other devices in your local network, and it is not public. Its [manifest](manifest.md#network) can allow the first with `lan: true`, and [make it public](routes.md#open-an-app-to-the-internet). Each image has a fixed digest, so its content cannot change without an update.
