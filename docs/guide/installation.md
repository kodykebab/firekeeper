# Install Firekeeper

Use this guide for a fresh installation. For an existing cluster, [read the upgrade guide](upgrade.md) first. The upgrade from v0.4.0 discards the last GitHub build log of each app.

## Before you start

- Use Debian 12, Debian 13 or Ubuntu 24.04 on amd64 or arm64. Server roles need systemd, a private LAN address and a working package manager.
- Sign in as a regular user with sudo access. Use an interactive terminal. For SSH, use `ssh -t`.
- Install Bash, curl, CA certificates and OpenSSL 3. Allow outbound access to GitHub, your distribution's package mirrors and any image registry you use.
- Have a password manager ready. The controller shows its recovery key once.

## Start setup

The installer ships with releases starting at v0.5.0. It runs the script downloaded from GitHub as your user. Review the script first if you prefer.

```sh
curl -fsSL https://github.com/kodykebab/firekeeper/releases/latest/download/install.sh | bash
```

The script asks before installing the CLI. It checks the signed release checksums and the exact CLI package for your architecture. The CLI opens the setup wizard. If you already have this version, run `fk setup` directly.

### Inspect the script first

Download `install.sh` and `install.sh.sig` from the same [release](https://github.com/kodykebab/firekeeper/releases). Use a trusted copy of [release.pub](../../cmd/firekeeper/release.pub). Inspect the file and run it only if the signature check succeeds.

```sh
less install.sh
openssl pkeyutl -verify -pubin -inkey release.pub -rawin -in install.sh -sigfile install.sh.sig && bash install.sh
```

You can also [install the packages manually](quick-start.md#1-install).

## Choose a role

Use the arrow keys or a number and press Enter. Escape cancels the menu. The CLI stays installed for every role.

| Role | Use it for |
| --- | --- |
| Controller and agent | Your first host. It manages the cluster and runs apps. |
| Controller only | A separate machine that manages the cluster. Add an agent before deploying. |
| Agent only | Another host for workloads. Have an admin run `fk node invite NAME` on the controller. |
| Command line only | A computer for managing an existing cluster. [Join as a device](quick-start.md#use-a-second-computer). |

For an agent, choose rootless Podman unless you need Docker. Access to Docker gives the agent the power of root. Setup uses the local Docker socket or offers to install the distribution's Docker package. It does not adopt existing containers.

## Bring the host online

1. Review the package list and confirm installation. Setup checks the signature and checksum of each Firekeeper package. It uses sudo for changes to the host.
2. For a new controller, save the recovery key away from this host and confirm the requested characters. Start the controller. Your account is the first admin.
3. For a new agent, confirm the runtime setup. On a combined host, choose the node name. On a separate host, paste only the invitation token at the hidden prompt.
4. Compare the agent fingerprint with the controller's record. Approve only a match. On a separate controller, use `fk node list` and `fk node approve NAME FINGERPRINT`. Start the agent.
5. Check `fk doctor`. On the controller, `fk node list` should show the node online. The agent alone cannot verify the controller's approval.

On a combined host, setup offers an optional nginx example. If you accept, run `curl http://localhost:8080` on that host. Expect the nginx welcome page. Remove the sample with `fk rm hello`. Setup leaves an existing stack named `hello` alone.

Run `fk ui` on the computer with your browser or use the [dashboard](command-line.md#dashboard). The local web UI listens only on that computer. See [remote access](remote-access.md) for a phone or another computer.

## If setup stops

Run `fk doctor` as the original user. It checks installed program versions, services and device access. On an agent, sudo runs a read-only runtime check as the service user. For a local controller, these commands expect the default listener on 127.0.0.1 port 7443.

If Podman starts but the first container fails with a netavark error on Ubuntu 24.04, check `dpkg -s iptables`. If the package is missing, install it with `sudo apt install iptables`, then run `fk retry hello/web` for the sample.

Run `fk setup` again to continue with the roles installed on the host. It keeps existing configurations and asks before starting inactive services. It never upgrades an older installation. If the package manager reports a partial installation, fix that first.

If the agent saved only part of an enrollment, check the controller's node list before doing anything else. Reuse the original invitation with the same agent key when retrying enrollment. Do not delete either identity. For a lost controller, follow [controller recovery](restore.md).
