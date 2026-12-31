# Contribute to Firekeeper

For a bug, search [existing issues](https://github.com/kodykebab/firekeeper/issues) first. Describe your version, OS, runtime and the smallest steps that reproduce it. Redact identifying information and use [private reporting](SECURITY.md) for security concerns.

## Build and test

Use disposable resources for integration and package tests. Some tests start containers, change services or simulate failure. Run only against a dedicated test environment.

The programs need Go, and the web UI needs Node.js 22.

```sh
npm --prefix web ci
npm --prefix web run build
export GOFLAGS=-tags=ts_omit_peerapiserver,ts_omit_portmapper,ts_omit_logtail
go build -o bin/ ./cmd/...
go test ./...
```

The tags remove parts of the Tailscale library that would listen on every address of the host, open a port on the home router or send logs. Without them, the controller refuses to connect to Tailscale, and one test is skipped.

On a disposable Linux host, set `FIREKEEPER_TEST_AGENT` to the absolute path of the built agent and `FIREKEEPER_TEST_RUNTIME` to its runtime socket, such as `unix:///var/run/docker.sock`. The following test contacts Docker Hub, schedules a BusyBox update, restarts the test controller and reads back both the live and backed-up marker. Use a local filesystem for `TMPDIR`.

```sh
FIREKEEPER_TEST_REGISTRY=1 go test ./tests -run '^TestHostRegistryUpdate$' -count=1 -v
```

This command builds the packages with [GoReleaser](https://goreleaser.com). They appear in `.tmp/release`.

```sh
goreleaser release --snapshot --clean --skip=sign,docker
```

`sh packaging/test/run.sh debian` or `fedora` then installs them on a disposable host in Docker, runs a stack and restarts the host. [How to make a release](docs/releasing.md) covers the signed packages.

## Documentation

Use Python 3.12 or later. The build creates a virtual environment and checks links. Changes to the documentation or its build on `main` publish to [GitHub Pages](https://kodykebab.xyz/firekeeper/). Pull requests produce a preview artifact in CI.

```sh
sh packaging/docs.sh
.tmp/docs/bin/mkdocs serve -a 127.0.0.1:8000
```

Run `go generate ./client` after changing the supported protobuf reads. CI builds the monitor example outside the module and checks the generated field reference for drift.

The build writes to `.tmp/site`. Keep generated site files out of commits. Check links, examples and results in the rendered pages.

## Send a change

Use a focused branch. Add a regression test for a fix, update the affected guides and run formatting, vet and relevant tests. Explain what changed and which scenarios you verified. Keep keys, local paths, personal data and build output out of the diff.
