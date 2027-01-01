# Firekeeper documentation

Run containers and virtual machines on your own Linux hosts. [Watch the one-minute launch film](media/firekeeper-launch.mp4), [take the two-minute Carbon tour](media/firekeeper-tour.mp4) or [explore the features](guide/features.md).

These guides follow the selected branch or tag. For a [published release](https://github.com/kodykebab/firekeeper/releases), open its source tag and read the matching `docs` directory. The main branch can include upcoming features.

## Start with one host

| Goal | Guide |
| --- | --- |
| Run a web server on a fresh host | [Guided installation](guide/installation.md) or [manual quick start](guide/quick-start.md) |
| See the workflow first | [Follow the Carbon tour by timestamp](guide/demos.md#carbon-tour) |
| Understand what runs where | [Controller, agents, stacks and workloads](guide/concepts.md) |
| Update an existing cluster | [Upgrade and export old build logs](guide/upgrade.md) |

## Deploy and connect

- [Install a catalog app or database](guide/apps.md), [build from a directory or GitHub](guide/deploy.md) or [deploy functions](guide/deploy.md#deploy-functions).
- [Import a Compose file](guide/import.md) or [adopt existing containers](guide/adopt.md). Review the plan before changing who controls them.
- [Schedule a task](guide/tasks.md) or [create a virtual machine](guide/vms.md).
- [Route traffic to an app](guide/routes.md) and [reach the cluster remotely](guide/remote-access.md).

## Operate and recover

- [Compare resources](guide/resources.md), [trace dependencies](guide/topology.md) and [measure disk use](guide/storage.md).
- [Review updates](guide/apps.md#update), [evacuate a node](guide/maintenance.md) or [check recovery readiness](guide/backup.md#review-protection).
- [Diagnose a problem](guide/troubleshooting.md), [open a shell](guide/shell.md) or [configure alerts](guide/messages.md).
- [Explore insights](guide/insights.md), [collect Prometheus metrics](guide/prometheus.md) or [let a host sleep](guide/host-sleep.md).
- [Back up and restore app data](guide/backup.md), [move a stack](guide/move.md) or [recover the controller](guide/restore.md).

## Reference

[Manifest](guide/manifest.md) · [CLI and dashboard](guide/command-line.md) · [Private read API](guide/api.md) · [API reference](guide/api-reference.md) · [Security and roles](guide/security.md) · [Release process](releasing.md)

For a reproducible problem, check [open issues](https://github.com/kodykebab/firekeeper/issues) first. Include the version, runtime, steps and expected result. Remove credentials, private addresses and personal data. For sensitive reports follow the [security policy](../SECURITY.md).
