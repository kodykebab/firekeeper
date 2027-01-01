# What Firekeeper can do

Use [search and notifications](command-line.md#navigate-the-cluster) in Carbon or Bonfire, or [follow jobs in the terminal](command-line.md#dashboard).

Start on [one Linux host](installation.md) with Docker or Podman. Add [more nodes](quick-start.md#3-add-the-host) as your apps grow. Each agent keeps its workloads running from saved instructions when the controller goes offline.

[Watch the one-minute launch film](../media/firekeeper-launch.mp4) or [follow a trail journal across three hosts in Carbon](demos.md#carbon-tour).

## Bring an app

| Starting point | What Firekeeper does | Guide |
| --- | --- | --- |
| A service you want to install | Search 40 apps by category and resource needs. Firekeeper sets up storage, credentials and health checks. Attach PostgreSQL or Valkey and pass its address to the app as a secret. | [Catalog and databases](apps.md) |
| Source on your computer | Builds a Dockerfile or uses buildpacks. A node stores the images for the cluster. | [Deploy from source](deploy.md) |
| A GitHub repository | Suggests a build, port and databases. Follows a branch and can build from a subdirectory. | [Connect GitHub](deploy.md#deploy-from-github) |
| A Compose file | Writes a manifest for review and offers to save sensitive values as secrets. | [Import Compose](import.md) |
| A running container | Observe it, take over its lifecycle or convert it to a stack with managed updates and backups. | [Existing containers](adopt.md) |
| A container image | Describe resources, dependencies, links, health checks, volumes and network access in YAML. Review the plan before applying it. | [Manifest reference](manifest.md) |
| An occasional job | Deploy a [function](deploy.md#deploy-functions), run a task on demand or schedule a container or HTTP call. | [Scheduled tasks](tasks.md) |
| A virtual machine | Create a VM with libvirt or use an existing one. Connect with `fk ssh`. | [Virtual machines](vms.md) |

## Decide what runs where

[Follow connections on the topology map](topology.md) from a host to an app, its routes, dependencies, storage and backups.

[Inspect disk capacity, device state and growth](storage.md) in **Storage**. See what each app uses, identify copies left by moves and [choose a storage location](storage.md#choose-storage-for-a-stack).

[Compare node capacity and current usage](resources.md) in the CLI or **Resources**. Choose a [placement strategy](resources.md#placement-rules), review [power history](resources.md#plan-for-host-sleep) and [preview a rebalance](resources.md#preview-a-rebalance) before approving moves.

**Where should a new app go?** Omit `node` and run `fk diff -f stack.yaml`. Firekeeper checks which hosts can run the stack, including memory and port requirements. It favors disks with room to grow, preserves host sleep schedules and prefers to keep apps away from their backups. It then considers which hosts are awake, placement preferences and the selected strategy. The [placement rules](manifest.md#automatic-choice-of-the-node) explain the order. The plan shows the choice before you apply it.

**What if a server fills up?** Open **Overview** or run `fk insights`. Firekeeper forecasts disk exhaustion and suggests changes to memory, CPU and sleep settings. Under memory pressure it can recommend a [move](move.md) and show how much room the destination would have. You choose which [suggestions](insights.md) to apply.

**What can sleep?** An [idle container](manifest.md#idle-workloads) can freeze to save CPU and later stop to release memory. The next routed visit wakes it. Use `fk idle` to compare time asleep with wake latency. For a whole [sleeping host](host-sleep.md), a second node can wake it over the LAN.

**How do I take a host offline?** [Preview an evacuation](maintenance.md), resolve blockers and confirm the moves. Check the maintenance hold. When the node returns, end the hold and review redistribution.

## Ship changes

[Check for new images](apps.md#update) in public registries and review catalog releases. Approve updates individually or [in batches](apps.md#review-several-updates). [Schedule a window](apps.md#schedule-a-maintenance-window) for reviewed changes and cancel before they start.

Use [variables](manifest.md#variables) for configuration and [secrets](manifest.md#secrets) for credentials. Import a Compose `.env` file or edit several values in the web UI and apply them in one restart. For GitHub deployments, choose the steps you need.

1. [Run checks before building](deploy.md#test-each-version-before-the-build), optionally with empty databases. Pull requests from branches in the same repository can run checks even without a preview.
2. Give pull requests [isolated previews](deploy.md#preview-a-pull-request) with their own addresses, volumes and secrets. Closing the request removes its preview and temporary data.
3. [Require GitHub results](deploy.md#wait-for-github) for the exact commit. [Report deployment status](deploy.md#show-the-result-on-github) back to GitHub.
4. Run a [migration with the new image](deploy.md#run-a-command-before-switching-versions) while the old version serves traffic. Plan for the [update rules](manifest.md#updates) that apply to shared storage and host ports.
5. Inspect logs and deployment history, [roll back an image](deploy.md#roll-back) or [restore data](backup.md#4-restore). An image rollback leaves database writes in place.

## Protect and move data

Open [Recovery](backup.md#review-protection) to compare protection across apps, run a drill, review controller snapshots and [plan for the loss of a host](backup.md#move-an-app-after-the-loss-of-a-host).

- Keep files in [named volumes](manifest.md#volumes). For an existing disk, pin the directory to its filesystem UUID so the app waits for the right mount.
- Schedule [encrypted backups](backup.md) to another disk, S3 or SFTP. Set [retention](manifest.md#backups), include database dumps and have Firekeeper [start an isolated copy](backup.md#3-check-that-a-backup-works) each week.
- [Download one file](backup.md#get-one-file), restore a second copy or bring the stack back on another node. A [move](move.md) uses the backup target to transfer data and updates routes for you.
- Configure [replacement on another host](move.md#after-the-loss-of-a-host) for a stateless service that can tolerate two copies. For a lost controller, use its [encrypted snapshot and recovery key](restore.md).

## Choose who can connect

| Audience | Connection |
| --- | --- |
| Your computer | Use `fk forward` for a [local port](deploy.md#2-create-and-deploy-the-app), a [container shell](shell.md) for maintenance or SSH for a VM. |
| Your home network | Give an app a [local route](routes.md) such as `notes.local`. The router follows the app across nodes. |
| Your phone | Join the controller to [Tailscale](remote-access.md) and sign in to the private dashboard with a passkey. |
| Remote nodes and CLI devices | Connect with Tailscale, [NetBird or another private network](remote-access.md#use-netbird-instead). |
| Public visitors | Expose a selected app with [Tailscale Funnel](routes.md#with-tailscale-funnel) or [Cloudflare Tunnel](routes.md#with-your-own-domain-through-cloudflare) on your domain. |

Approve devices and grant [viewer, operator or admin access](security.md#roles) across the cluster or for specific nodes and stacks.

## Run the cluster

- Use the [terminal dashboard](command-line.md#dashboard), Carbon or [Bonfire](command-line.md#choose-the-web-ui). The shrine reflects the same cluster health as Carbon. Follow events, inspect logs and manage workloads from the [CLI](command-line.md#everyday-commands).
- Send [alerts and recovery messages](messages.md) through ntfy, Gotify, Discord, Telegram, email or a webhook. Filter each channel by category, severity and stack.
- Collect [Prometheus metrics](prometheus.md), script with [JSON output](command-line.md#in-a-script) or build a dashboard with the [private Go client](api.md) and [API field reference](api-reference.md).
- [Investigate a problem](troubleshooting.md) or [upgrade the cluster](upgrade.md).
