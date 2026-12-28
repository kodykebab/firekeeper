# Deploy an app

`fk deploy` builds an app from a directory with a Dockerfile and runs it. You need no account at an image registry.

## 1. Choose a node for the images

One node keeps the images of all apps. Create a directory there:

```sh
sudo install -d -o firekeeper -g firekeeper -m 700 /srv/firekeeper-images
```

Add it to `/etc/firekeeper/agent.yaml` on this node, then restart the agent with `sudo systemctl restart firekeeper-agent`:

```yaml
images: /srv/firekeeper-images
```

The other nodes need no setting. They get the images from this node on TCP port 7444, so they must reach that port.

## 2. Describe the app

Use `build` instead of `image` in the [manifest](manifest.md#containers):

```yaml
apiVersion: firekeeper/v1
kind: Stack
name: shop
node: homelab
workloads:
  web:
    container:
      build: { dockerfile: Dockerfile }
      memory: 256Mi
    health: { http: { port: 8080, path: / } }
```

```sh
fk apply -f shop.yaml
```

The workload now waits with the reason `NOT_DEPLOYED`.

## 3. Deploy

Run this in the directory of the app:

```sh
fk deploy shop/web
fk forward shop/web 8080
```

`fk deploy` sends the directory to a node, shows the log of the build, and waits until the new version runs. A failed build changes nothing. When the new version does not start, the old one [continues to run](manifest.md#updates).

An app without volumes and `ports` runs twice for a short time, the old version and the new one. `fk deploy` warns when the node has no memory for both, and continues.

A later `fk apply` keeps the deployed image. A changed file in the directory needs a new `fk deploy`.

## Roll back

```sh
fk deploys shop/web
fk rollback shop/web
```

`fk rollback` returns to the version before the current one. `--to IMAGE` selects another one from the list. The configuration and the data of the app stay as they are. The web UI shows the same list on the page of the workload.

Firekeeper keeps the last five versions of each app. A rollback needs no build, but the node with the images must be online when the node of the app no longer has the image.

## What the build can use

- The files of the directory, without those in `.dockerignore`. Put files with passwords there, because an image can contain every file. The packed directory can have at most 512 MiB.
- 30 minutes, and half of the memory of the node, or 512 MiB if that is more.
- The classic builder. Features of BuildKit, such as `RUN --mount`, do not work with Docker.

Firekeeper builds on the online node with the most free memory. The node must have the same processor type as the node of the app. `--on NODE` selects a node. A node does one build at a time.

The node that builds keeps the newest image of each app for 7 days, so that the next build is faster. After a failed build on Docker, some layers can stay. `docker image prune` removes them.
