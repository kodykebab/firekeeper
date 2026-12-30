# Quick start

This guide installs the controller and an agent on one Linux host with systemd, and then runs a web server. The agent uses rootless Podman.

## 1. Install

Download the packages `firekeeper-cli`, `firekeeper-controller` and `firekeeper-agent` for your host from the [releases](https://github.com/kodykebab/firekeeper/releases) into an empty directory.

Take `checksums.txt` and `checksums.txt.sig` of the same release and [release.pub](../../cmd/firekeeper/release.pub) too, and check the packages. This needs OpenSSL 3:

```sh
openssl pkeyutl -verify -pubin -inkey release.pub -rawin -in checksums.txt -sigfile checksums.txt.sig
sha256sum --check --ignore-missing checksums.txt
```

Both commands must succeed. Then install the packages and Podman. On Debian or Ubuntu:

```sh
sudo apt install podman ./firekeeper-*.deb
```

Podman must have `netavark` for its networks. Debian 12, Ubuntu 24.04 and later versions install it with Podman. Ubuntu 22.04 does not have it.

## 2. Start the controller

```sh
sudo fk init
sudo systemctl enable --now firekeeper-controller
fk status
```

`fk init` shows the recovery key once. Save it in a password manager. Without it, you cannot [restore a lost controller](restore.md).

Run `fk init` with sudo from your own account. Your account then becomes the first admin.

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

`fk rm hello` removes the stack. Volume data always stays.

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
