# Turn a compose file into a stack

`fk import` writes a [manifest](manifest.md) from a compose file. It starts nothing and changes nothing in your compose project.

```sh
cd shop
fk import compose.yaml --node homelab
```

The command reads `.env` and each `env_file`, and does this:

- It writes `compose.firekeeper.yaml`. Choose a different file with `--output shop.yaml`. Review it with `fk diff` before running `fk apply`.
- It lists each setting that it leaves out or changes.
- It saves passwords and tokens as [secrets](manifest.md#secrets) when you agree. The manifest contains only their names.

The page Apply manifest in the web UI has the same import. There you paste the file and the content of `.env`.

To keep your present containers instead, [let Firekeeper manage them as they are](adopt.md).

## What is different

- Each container has a memory limit. Without one in the compose file, it is 512 MiB.
- The containers of the stack find each other by name, but do not reach other devices in your local network. Set [`lan: true`](manifest.md#network) for a container that needs them.
- An app with `build` starts after its first [`fk deploy`](deploy.md).
- A directory of the host becomes a volume. Services that mount the same directory share this volume.
- A volume holds a directory and never a single file. A mounted file becomes a secret, and the list shows the command that saves it.
- Firekeeper runs no command for a health check. It converts a check that asks for a page of the container. Give a database a check such as `health: { tcp: 5432 }`.
- `privileged`, `devices`, `network_mode`, the socket of the runtime and similar rights over the host do not exist in Firekeeper.

## Bring your data

The new volumes start empty, and your old data stays where it is. To use the old data, copy it into a directory of its own before the first `fk apply`:

1. Stop the compose project with `docker compose stop`, so that nothing changes the files during the copy.
2. Create the directory on the node. The command prints two lines for the manifest:

   ```sh
   sudo firekeeper-agent volume create /srv/shop/pgdata
   ```

3. Put the two lines in place of `pgdata: {}` in the manifest.
4. Copy the files. `docker volume inspect shop_pgdata` shows where a volume of Docker is:

   ```sh
   sudo cp -a /var/lib/docker/volumes/shop_pgdata/_data/. /srv/shop/pgdata/
   ```

5. Run `fk apply -f compose.firekeeper.yaml`, and check the app.

In rootless Podman, a user of a container has another number on the host, so the files of Docker have the wrong owner. [Change it](troubleshooting.md) with `podman unshare chown`, or load a dump of the old database instead.

Keep the old containers and volumes until the new stack works and has a [backup](backup.md).
