# Plan node maintenance

As a cluster admin, open **Nodes**, select a node and open **Maintenance**. Choose **Preview evacuation**. In the CLI, run the first command for automatic placement. Use the second to choose a destination for one stack.

```sh
fk node drain studio
fk node drain studio --to notes=office
```

The preview changes nothing. Each move interrupts service. Check the estimated copy, available memory and link warnings. Resolve every blocker before maintenance.

Firekeeper plans the largest memory limits first. Each destination must stay awake and retain at least 25% of host memory after the move. Placement labels, required storage locations and [volume copy checks](resources.md#preview-a-rebalance) still apply. The planner considers at most 16 moves and 512 stack and host pairs. For larger clusters, [move individual stacks](move.md) first.

A move cannot put a stack with volumes on the node that holds its directory backups. Choose another destination with enough free space. Use `fk storage` to check the destination mount.

Check hosts that run a router, store images or keep backups. Review unmanaged workloads yourself. Firekeeper cannot evacuate VMs or containers created by another tool. The controller can identify a shared Linux boot or a matching network address. Check where your controller runs before taking a host offline.

## Evacuate and return a node

Choose **Evacuate node** and confirm. Keep the page open. In the CLI, supply the same overrides when you apply.

```sh
fk node drain studio --to notes=office --apply
fk node maintenance studio
```

Firekeeper rechecks each move and waits for success. After the last move, the controller checks its assignments and requests the agent's saved workloads before and after placing the hold. A new stack or migration cannot target a node reporting a hold. Check the hold and any local services before disconnecting power. Update your manifests to match the new placement.

If you leave or lose the connection, the current move can finish. Later steps wait for a new preview. Check `fk move notes` and the maintenance state before continuing. Completed moves stay in place.

When the host returns, choose **End hold** then **Preview redistribution**, or run `fk node resume studio`. Review the new spread plan. Apply it separately with `fk rebalance --strategy spread --apply`.

A maintenance hold alone stops enforcement. It leaves existing containers in place.
