# Firekeeper

Run apps and virtual machines on your own Linux hosts. Choose from 40 [catalog apps](docs/guide/apps.md), import Compose or deploy from GitHub. [Map your cluster](docs/guide/topology.md), [compare capacity](docs/guide/resources.md), [evacuate a host](docs/guide/maintenance.md) and [check your backups](docs/guide/backup.md#review-protection).

[Watch the v0.6.0 launch film (1 min)](https://kodykebab.xyz/firekeeper/media/firekeeper-launch.mp4) · [Take the Carbon tour (2 min)](https://kodykebab.xyz/firekeeper/media/firekeeper-tour.mp4) · [Explore all features](docs/guide/features.md)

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

Expect an online node, a running `hello/web` and the nginx welcome page. Run `fk ui` on your enrolled computer to open the browser. Remove the sample with `fk rm hello`.

## See it work

[Follow the Carbon tour](docs/guide/demos.md) to see how Firekeeper places a trail journal, checks its backup and moves it twice without losing an entry.

[Run your first app](docs/guide/demos.md#run-your-first-app) from a manifest and check the response.

![Carbon shows the plan, the running hello stack and its nginx response](docs/media/first-app.gif)

[Deploy your app](docs/guide/deploy.md) · [Private API](docs/guide/api.md) · [Back up data](docs/guide/backup.md) · [Troubleshooting](docs/guide/troubleshooting.md) · [Apache 2.0](LICENSE)
