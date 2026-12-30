# How Firekeeper works

On a single host, install a controller, an agent and the CLI. On a larger network, keep one controller and give each workload host its own agent. The controller needs a private address reachable by the agents and your computers.

| Component | Responsibility |
| --- | --- |
| Controller | Keeps the desired state, grants and history. Accepts changes and coordinates agents. |
| Agent | Manages local containers or VMs, reports observations and continues working from its saved instructions when disconnected. |
| Device | Uses an approved identity to query or change the cluster. The CLI and its local web UI use the same device. |

## Follow a change

In the [sample manifest](quick-start.md#4-run-a-stack), `hello` is the **stack**, a group of workloads on one node. Its only **workload**, `web`, runs an nginx container. The name `hello/web` identifies it in CLI commands.

1. Review the plan. Applying it saves the requested state on the controller.
2. The agent on the chosen node pulls the image and starts the container. A disconnected node can apply a saved change when it reconnects.
3. Read `fk status` and `fk show hello/web`. Check the observation time. Then request the page from the host. A running process alone cannot prove the page works.

## Understand an update

A build can fail while the current version keeps serving. Check [deployment history](deploy.md#follow-a-build) separately from current health.

Without a volume or host port, a new version can start alongside the old one. Configure a health check to gate the switch. With either resource, the old instance stops first. Plan for downtime and verify the result. See [update rules](manifest.md#updates).

A command before deployment can change a database even when the new image never becomes healthy. Check its effects before retrying. Image rollback cannot undo those writes.

## Protect your data

Container files are replaceable. Use [volumes](manifest.md#volumes) for data, configure [backups](backup.md) and practice a restore to a second directory. Removing an ordinary stack leaves volume data behind. Removing a preview deletes its temporary data. VM backups require a separate tool.

A [controller snapshot](restore.md) holds cluster state. Restoring it loses controller changes made after that snapshot. Keep the recovery key away from the host and protect it like a cluster admin credential.
