# Firekeeper

Firekeeper runs containers and VMs on your own machines. You describe a stack in a file, and Firekeeper keeps the stack in that state. It continues when the controller is offline, and it never shows an old state as if it were current.

Firekeeper is young. Try it first on machines that you can set up again.

## Start here

Use the [quick start](docs/guide/quick-start.md) for a fresh Linux host. These guides describe the code at the selected Git tag or branch. For a [published release](https://github.com/kodykebab/firekeeper/releases), select its tag in the branch menu to read the matching guides. The main branch can include unreleased features.

Upgrading from v0.4.0? [Export the last GitHub build log of each app](docs/guide/upgrade.md#from-v040-to-v050) before replacing the CLI. The v0.5.0 upgrade discards these logs.

## Parts

| Program | Where it runs | What it does |
| --- | --- | --- |
| `firekeeper-controller` | One small machine | Keeps the wanted state and the history |
| `firekeeper-agent` | Each host with workloads | Creates, starts and stops the workloads |
| `fk` | Your computer | Changes and shows the cluster. `fk ui` opens the web UI. |

The controller and an agent can share one host.

## Guides

- [Guided installation](docs/guide/installation.md) (from v0.5.0)
- [Quick start](docs/guide/quick-start.md)
- [Use the command line](docs/guide/command-line.md)
- [Install apps and databases](docs/guide/apps.md)
- [Deploy an app](docs/guide/deploy.md)
- [Deploy functions](docs/guide/deploy.md#deploy-functions)
- [Manage containers that you already have](docs/guide/adopt.md)
- [Turn a compose file into a stack](docs/guide/import.md)
- [Run a task on a schedule](docs/guide/tasks.md)
- [Create a VM](docs/guide/vms.md)
- [Open an app in the browser](docs/guide/routes.md)
- [Open a shell in a container](docs/guide/shell.md)
- [Use Firekeeper away from home](docs/guide/remote-access.md)
- [Back up and restore](docs/guide/backup.md)
- [Move a stack to another node](docs/guide/move.md)
- [Get a message when something fails](docs/guide/messages.md)
- [Review resource use and suggestions](docs/guide/insights.md)
- [Read the metrics with Prometheus](docs/guide/prometheus.md)
- [Let a host sleep](docs/guide/host-sleep.md)
- [Upgrade Firekeeper](docs/guide/upgrade.md)
- [Manifest reference](docs/guide/manifest.md)
- [Security limits](docs/guide/security.md)
- [Restore a lost controller](docs/guide/restore.md)
- [Troubleshooting](docs/guide/troubleshooting.md)

## Development

The programs need Go, and the web UI needs Node.js 22.

```sh
npm --prefix web ci
npm --prefix web run build
export GOFLAGS=-tags=ts_omit_peerapiserver,ts_omit_portmapper,ts_omit_logtail
go build -o bin/ ./cmd/...
go test ./...
```

The tags remove parts of the Tailscale library that would listen on every address of the host, open a port on the home router or send logs. Without them, the controller refuses to connect to Tailscale, and one test is skipped.

This command builds the packages with [GoReleaser](https://goreleaser.com). They appear in `.tmp/release`.

```sh
goreleaser release --snapshot --clean --skip=sign,docker
```

`sh packaging/test/run.sh debian` or `fedora` then installs them on a disposable host in Docker, runs a stack and restarts the host. [How to make a release](docs/releasing.md) covers the signed packages.

## License

[Apache License 2.0](LICENSE)
