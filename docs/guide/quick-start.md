# Quick start

This guide installs the controller and an agent on one Linux host with systemd, and then runs a web server. The agent uses rootless Podman.

From v0.5.0, [guided installation](installation.md) covers steps 1 through 3. If you accept the sample, skip step 4 too.

## 1. Install

These steps use Debian or Ubuntu with OpenSSL 3. For an existing cluster, [read the upgrade guide](upgrade.md) before installing any package. The upgrade from v0.4.0 discards the last GitHub build log of each app.

Choose a [release](https://github.com/kodykebab/firekeeper/releases). On the host, run `dpkg --print-architecture` to find your architecture, either `amd64` or `arm64`. Download these files into an empty directory:

- The `.deb` files for `firekeeper-cli`, `firekeeper-controller` and `firekeeper-agent` for that architecture.
- `checksums.txt` and `checksums.txt.sig` from the same release.
- The public verification key [release.pub](../../cmd/firekeeper/release.pub) from the Firekeeper repository.

Open a terminal in that directory. Enter the version from the release tag without the leading `v` when prompted. The commands verify the signature and all three packages before asking for permission to install them.

```sh
(
  set -eu
  printf 'Release version without v: '
  read -r version
  case "$version" in
    ''|*[!0-9.]*) echo 'Enter a release number such as 0.4.0.' >&2; exit 1 ;;
  esac
  arch=$(dpkg --print-architecture)
  openssl pkeyutl -verify -pubin -inkey release.pub -rawin -in checksums.txt -sigfile checksums.txt.sig
  set --
  for program in cli controller agent; do
    file="firekeeper-${program}_${version}_linux_${arch}.deb"
    awk -v file="$file" '$2 == file' checksums.txt | sha256sum --check --strict
    set -- "$@" "./$file"
  done
  sudo apt install podman uidmap netavark iptables dbus-user-session "$@"
)
```

Expect `Signature Verified Successfully` and an `OK` for each file. If verification fails, check the version and architecture and download the files again.

Podman must have `netavark` for its networks. Debian 12, Ubuntu 24.04 and later versions install it with Podman. Ubuntu 22.04 does not have it.

## 2. Start the controller

```sh
sudo fk init
sudo systemctl enable --now firekeeper-controller
fk status
```

`fk init` shows the recovery key once. Save it in a password manager. Without it, you cannot [restore a lost controller](restore.md).

Run `fk init` with sudo from your own account. Your account then becomes the first admin.

### Custom controller settings

To reuse an age recovery key, give `fk init --recovery-recipient` the public recipient and keep the private key offline. Both `fk init` and [`fk controller restore`](restore.md) accept `--listen` for private addresses with ports, `--config` for the configuration file and `--directory` for state. Keep the service configuration in sync with those paths.

## 3. Add the host

Prepare the host, then create an invitation:

```sh
sudo firekeeper-agent-setup podman
fk node invite homelab
```

Run the command that `fk node invite` prints. It shows a fingerprint. Approve the node with this fingerprint, then start the agent:

```sh
fk node approve homelab FINGERPRINT
sudo systemctl enable --now firekeeper-agent
fk node list
```

The node is `online` after a few seconds.

To add another host, install only `firekeeper-agent` there and repeat this step. The host must reach the controller on TCP port 7443. For `fk ssh` and `fk forward`, your computer must reach the host on TCP port 7444.

## 4. Run a stack

Save this as `hello.yaml`:

```yaml
apiVersion: firekeeper/v1
kind: Stack
name: hello
node: homelab
workloads:
  web:
    container:
      image: docker.io/library/nginx:1.29-alpine
      memory: 64Mi
      ports:
        - { container: 80, host: 8080 }
    health: { http: { port: 80, path: / } }
```

```sh
fk apply -f hello.yaml
curl http://localhost:8080
```

`fk apply` shows its plan, asks before it changes something, and [waits](command-line.md) until the app runs. The port is open only on the host itself. Add `bind: lan` to the port to open it for your network.

## 5. Look around

| Command | Shows |
| --- | --- |
| `fk` | A [dashboard](command-line.md#dashboard) with apps, nodes and events |
| `fk status` | Nodes, workloads and problems |
| `fk logs -f hello/web` | The output of the container |
| `fk top` | CPU, memory, network and disk use |
| `fk idle` | The sleep of the workloads with [`idle`](manifest.md#idle-workloads) |
| `fk insights` | [Suggestions](insights.md) for better limits, and a warning before a disk is full |
| `fk backup` | The last backup of each stack |
| `fk ui` | The [Carbon or Bonfire web UI](command-line.md#choose-the-web-ui) in your browser |
| `fk discover` | Containers and VMs that Firekeeper does not manage. [Take over](adopt.md) your containers. |

`fk rm hello` removes the sample stack. Ordinary stack volumes stay on the host. Removing a preview also removes its temporary data.

## Use a second computer

Run `fk device invite --role admin` on the first computer, and `fk device join TOKEN` on the second one. Then compare the fingerprint and approve it with `fk device approve`.

A phone, or a computer without `fk`, uses the [web UI in its browser](remote-access.md). The same page shows how to use Firekeeper away from home.

## Upgrade

[`fk upgrade`](upgrade.md) brings all hosts to a new version. Read the upgrade guide before replacing `fk` to see what to save.

## Keep data

A container loses its files when a new one replaces it. A volume keeps them. Add these lines to the manifest:

```yaml
volumes:
  data: {}
workloads:
  web:
    container:
      mounts:
        - { volume: data, path: /data }
```

The agent creates the directory on the host. You can also [choose a directory yourself](manifest.md#volumes). With rootless Podman, root in the container is the user `firekeeper` on the host, so an image that runs as another user can need another owner of its directory.

Then [turn on backups](backup.md) for the stack, and [get a message](messages.md) when something fails.
