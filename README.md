# Firekeeper

Run apps and virtual machines on your own Linux hosts. Choose from 40 [catalog apps](docs/guide/apps.md), import Compose or deploy from GitHub. [Map your cluster](docs/guide/topology.md), [compare capacity](docs/guide/resources.md), [evacuate a host](docs/guide/maintenance.md) and [check your backups](docs/guide/backup.md#review-protection).

[Explore all features](docs/guide/features.md) · [Watch the one-minute launch video](https://kodykebab.xyz/firekeeper/media/firekeeper-launch.mp4) · [Take the two-minute tour](https://kodykebab.xyz/firekeeper/media/firekeeper-tour.mp4)

[Documentation](https://kodykebab.xyz/firekeeper/) · [Releases](https://github.com/kodykebab/firekeeper/releases) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Install

Start on a fresh Debian 12 or 13 or Ubuntu 24.04 host with systemd, amd64 or arm64, Bash, curl, CA certificates and OpenSSL 3. Use a regular account with sudo in an interactive terminal.

**Upgrading from v0.4.0?** [Save each app’s last GitHub build log](docs/guide/upgrade.md#from-v040-to-v050) before replacing the CLI. The upgrade discards those logs.

The guided installer ships starting with v0.5.0. [Inspect and verify the script](docs/guide/installation.md#inspect-the-script-first) or [install manually](docs/guide/quick-start.md).

```sh
curl -fsSL https://github.com/kodykebab/firekeeper/releases/latest/download/install.sh | bash
```

## Quick start

Choose **Controller and agent** and **rootless Podman**. Save the recovery key, compare the node fingerprints and accept the sample app. Check the result on the same host.

```sh
fk doctor
fk status
curl http://localhost:8080
```

Expect an online node, a running `hello/web` and the nginx welcome page. Run `fk ui` on your enrolled computer to open the browser. Switch between Carbon and Bonfire under **Settings → Appearance**. Remove the sample with `fk rm hello`.

## See it work

[Follow the tour](docs/guide/demos.md) from a catalog install to encrypted backups, placement suggestions and pull request previews.

**Carbon** · Review a manifest and run a web server. [Steps and video](docs/guide/demos.md#run-your-first-app)

![Carbon shows the plan, the running hello stack and its nginx response](docs/media/first-app.gif)

**Bonfire** · Inspect a failed build and check the previous version. [Steps and video](docs/guide/demos.md#investigate-a-failed-build)

![Bonfire shows a failed build, the failing command and the shop still serving version 1](docs/media/failed-build.gif)

[Deploy your app](docs/guide/deploy.md) · [Private API](docs/guide/api.md) · [Back up data](docs/guide/backup.md) · [Troubleshooting](docs/guide/troubleshooting.md) · [Apache 2.0](LICENSE)
