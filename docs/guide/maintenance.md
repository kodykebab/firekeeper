# Plan node maintenance

As a cluster admin, open **Nodes**, select a node and open **Maintenance**. Choose **Preview evacuation**. In the CLI, run the first command for automatic placement. Use the second to choose a destination for one stack.

```sh
fk node drain studio
fk node drain studio --to notes=office
```

The preview changes nothing. Each move interrupts service. Check the estimated copy, available memory and link warnings. Resolve every blocker before maintenance.

Firekeeper plans the largest memory limits first. Each destination must stay awake and retain at least 25% of host memory after the move. Placement labels, required storage locations and [volume copy checks](resources.md#preview-a-rebalance) still apply. The planner considers at most 16 moves and 512 stack and host pairs. For larger clusters, [move individual stacks](move.md) first.

Check hosts that run a router, store images or keep backups. Review unmanaged workloads yourself. Firekeeper cannot evacuate VMs or containers created by another tool. The controller can identify a shared Linux boot or a matching network address. Check where your controller runs before taking a host offline.

A maintenance hold alone stops enforcement. It leaves existing containers in place.
