# Troubleshooting

Start with `fk status`. It shows each problem with its reason. `fk show STACK/WORKLOAD` adds the details and the next step.

## A workload does not run

| Reason | Meaning | What to do |
| --- | --- | --- |
| `ACTION_FAILED` | The runtime refused five times, for example because a port is in use | Fix the cause in the detail, then run `fk retry` |
| `CRASH_LOOP` | The workload started five times in ten minutes | Read `fk logs`, fix the cause, then run `fk retry` |
| A backup drill cannot reach another copy on rootful Podman | Docker on the same host can block forwarding between containers | Check the forwarding policy and test on a dedicated host. Preserve isolation from the host and external networks. |
| `STOP_TIMEOUT` | The workload ignores the stop request | Wait, set `init: true`, or run `fk stop --force`, which can lose data |
| `IMAGE_UNAVAILABLE` | The image cannot be downloaded now, for example because the internet connection is down or the registry limits the downloads | Nothing. Firekeeper tries again after at most 5 minutes. `fk retry` tries again at once. |
| `VOLUME_NOT_READY` | The directory or its filesystem is absent, or it is read-only | Mount the right disk. Firekeeper checks again every 30 seconds. |
| `VERSION_FAILED` | The new version ended or was not healthy after two minutes. The old version still runs. | Read `fk logs`, which shows the new version. Then apply a corrected one. `fk retry` tries the same one again. |
| `NOT_DEPLOYED` | The app has `build` in its manifest and no image yet | Run [`fk deploy`](deploy.md). For an app from GitHub, `fk deploys` shows what is wrong. |
| `SWITCHING` | The new version starts next to the old one | Wait. The old version answers until the new one is healthy. |
| `DEPENDENCY` | Another workload is not started or not healthy yet | Look at that workload |
| `OPERATION_UNKNOWN` | A call to libvirt ended without a clear result | Check the VM on its host, then run `fk resolve` |
| `PAUSED` | Another tool paused the workload | Resume or stop it with that tool |
| `DUPLICATE` | Two containers have the same identity | Remove the wrong one on the host |
| `NEWER_GENERATION` | The host has a newer container than the controller knows | Check whether the controller was [restored](restore.md) |
| `CONTAINER_MISSING` | Another tool deleted the [existing container](adopt.md) | Run `fk rm` for the workload, then take over the new container |
| `REPLACED_RUNS` | Somebody started the old container after [`fk convert`](adopt.md#go-back) | Stop the old container. The new one then starts by itself |
| `CONTAINER_UNSAFE` | Another tool controls the existing container too, or changed its restart policy | Change what the detail names, or run `fk rm` |
| `DOMAIN_MISSING` | The VM does not exist on the host | Create it again, or run `fk rm` |
| `DOMAIN_UNSAFE` | A setting of the VM is not safe | Change what the detail names. The [guide for VMs](vms.md#use-an-existing-vm) lists the conditions. |
| `DOMAIN_CRASHED` | The VM crashed and is not shut off | Shut it off on the host, then run `fk retry` |

Firekeeper sends no forced stop by itself. When a new version fails, the old one stays only for a workload [without volumes and ports](manifest.md#updates). For the others, apply the old manifest or run `fk rollback` to go back.

## An app does not start or cannot connect

- **"this host cannot keep the container away from the local network":** the agent may not change the firewall, or `nft` is missing. Install `nftables`. On a Docker host, `/etc/systemd/system/firekeeper-agent.service.d/docker.conf` must contain `[Service]` and `AmbientCapabilities=CAP_NET_ADMIN`. Then run `sudo systemctl daemon-reload` and `sudo systemctl restart firekeeper-agent`.
- **The app does not reach its database:** use the name of the workload as the host, and the port inside the container. An app with `build` or `route` does not reach the address of the node.
- **The app does not reach a device at home:** set [`lan: true`](manifest.md#network).

## A node is not ready

| Reason | What to do |
| --- | --- |
| `RUNTIME_UNAVAILABLE` | Check that Podman, Docker or libvirt runs and that `/etc/firekeeper/agent.yaml` names the right socket |
| `STATE_UNWRITABLE` | The agent cannot save its state. Check the free space of `/var/lib/firekeeper-agent`. Running workloads continue. |
| `MAINTENANCE` | Someone set a hold. End it with `fk node unhold NODE`. |
| `RECOVERY_HOLD` | [Resolve the differences](restore.md#5-resolve-differences) |

## A node is offline

`fk status` shows the last known state and its age. The workloads can still run, because the agent does not need the controller.

1. Read the log on the node: `sudo journalctl -u firekeeper-agent -e`.
2. Check that the node reaches the controller on TCP port 7443.
3. Check that the node is approved: `fk node list`.
4. Look at `fk node show NODE`. After a change of its Tailscale machine, the node needs [a new approval](remote-access.md#3-connect-nodes-and-computers-elsewhere).
5. If the address of the controller changed, run `sudo -u firekeeper firekeeper-agent set-controller ADDRESS:7443`.

The agent service does not start before the node is enrolled.

A host that [sleeps](host-sleep.md) is not offline, and `fk status` shows it as `sleeping`. If it did not wake, see [its guide](host-sleep.md#when-a-host-does-not-wake).

## The controller does not start

Read its log: `sudo journalctl -u firekeeper-controller -e`.

- If the journal reports permission denied for `controller.yaml`, check the file and its parent directories with `namei -l /etc/firekeeper/controller.yaml`. A restrictive umask during setup can leave the file readable only by root. With the packaged service account, run `sudo chgrp firekeeper-controller /etc/firekeeper/controller.yaml`, then `sudo chmod 640 /etc/firekeeper/controller.yaml`. Check access with `sudo -u firekeeper-controller test -r /etc/firekeeper/controller.yaml` before running `sudo systemctl restart firekeeper-controller`. Keep the recovery key private.
- A new LAN address breaks the `listen` entry in `/etc/firekeeper/controller.yaml`. Correct the entry, and give the host a fixed address. Then tell your [nodes and devices](restore.md#4-reconnect-the-nodes).
- The controller refuses a database that a newer version wrote. Install the newer version.

## A container cannot write to its volume

The owner of the directory does not match the user in the container. With rootless Podman, root in the container is the user `firekeeper` on the host. Other users have IDs from the range of `firekeeper` in `/etc/subuid`. This command gives a directory to user 999 of the container:

```sh
cd / && sudo -u firekeeper podman unshare chown -R 999:999 /srv/data/notes
```

## A backup fails

`fk backup show STACK` names the reason. Firekeeper tries again after an hour, and at once after you change the manifest or the target.

- **"the target cannot be used":** the disk is not mounted, the server does not answer, or it refuses the key. For a directory, both nodes must be on and reach each other on TCP port 7444.
- **The dump failed:** the text after it comes from the command. Try the command with [`fk shell`](shell.md).
- **The freeze took longer than `freeze_limit`:** move large files that change often into a volume of their own and [exclude it](manifest.md#backups), or raise the limit.
- **The stack still holds the data that a restore replaced:** this needs disk space, but it is not an error. `fk backup discard STACK` deletes it.

## `fk ssh`, `fk forward` or `fk shell` fails

- Your computer must reach the node on TCP port 7444.
- The clocks of the controller and the node may differ by at most 60 seconds. The error names the difference.
- For a VM in a bridged network, Firekeeper knows the address only after the VM talked to its host.

## A route does not open

1. Open the address from `fk show STACK/WORKLOAD`. Without an address there, no node runs the [router](routes.md#1-choose-a-node-for-the-router).
2. When the browser shows a page of Firekeeper, the name and the router work. [The page says](routes.md#what-a-visitor-sees) what is missing.
3. Try the router without the name: `curl -H "Host: notes.local" http://192.168.1.20`. When this works, your device does not find the name. Check that it is in the same network and uses no VPN.
4. Read the log of the router node: `sudo journalctl -u firekeeper-agent -e`. It says when the port is in use or when another device has the name.

## A public app does not open

1. Run `fk show STACK/WORKLOAD`. When it says that the public address is not open, run the command that it names on the node with the router.
2. Run `sudo tailscale funnel status` on this node. It must show your port with a proxy to `http://127.0.0.1:7446`, `7447` or `7448`. After a new name for the machine in Tailscale, run `sudo firekeeper-agent-setup public PORT` again.
3. "Nothing here" means that no route has this `public_port`. The other pages mean the same [as at home](routes.md#what-a-visitor-sees).
4. When the browser does not find the name or reports the certificate, wait 10 minutes after the first setup.

With a [name in your own domain](routes.md#with-your-own-domain-through-cloudflare), step 1 is the same. Then run `fk cloudflare status`:

- **The tunnel is offline:** read `sudo journalctl -u firekeeper-tunnel -e` on the node with the router. A firewall must let `cloudflared` reach the internet on TCP and UDP port 7844.
- **A record already exists:** the name leads somewhere else in your Cloudflare DNS. Delete that record or choose another name. Firekeeper tries again every 30 seconds.
- **No domain contains the name:** the API key does not cover this domain. Create another key and run `fk cloudflare connect` again.
- **Cloudflare refuses the API key:** it expired or lacks a permission. Public apps continue, but names do not change until you connect with another key.

## The web UI does not open on a phone

Run `fk tailnet status`. It shows the address or the step that is missing.

- **The address does not load:** turn on Tailscale on the phone. It must be in the same Tailscale network as the controller.
- **The certificate failed:** the message names the cause. The controller tries again within 15 minutes.
- **The address ends with `firekeeper-1`:** an old machine still has the name. Delete it in the [list of machines](https://login.tailscale.com/admin/machines), rename the new one to `firekeeper`, and wait for the new certificate.
- **The passkey is not accepted:** the address changed, or an admin revoked the device. [Invite the browser again](remote-access.md#2-add-a-phone-or-a-browser).

## A metric is missing

`NOT_SUPPORTED` for the disk use of a rootless container means that the user session has no `io` controller. `firekeeper-agent-setup podman` sets this up before the first container starts.

## Stop all changes

`fk node hold NODE` stops every change on a node, and the workloads continue. Without the controller, run this on the node:

```sh
sudo -u firekeeper firekeeper-agent hold
```

Then `sudo -u firekeeper firekeeper-agent unhold` ends the hold.

## A deployment failed but the app still runs

The overview checks the latest attempt for each app in the recent deployment history. Select **Review deployment** to see its build log. The running app can still use the previous image. Check its state and response before retrying.

In a log, search filters the loaded lines. Scroll up to hold the current view while new output arrives. **Jump to latest** returns to the end. Workload logs start with the last 200 lines. Each live buffer holds up to 200,000 characters.
