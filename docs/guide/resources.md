# Plan cluster resources

Open **Resources** or run `fk resources`. Filter by host with `fk resources --node studio`. You see nodes covered by your grants. A dash means no live sample.

**Used** measures current host memory. **Available** starts from physical capacity and subtracts container limits, VM memory, observed workload commitments and a host reserve of 10% or 1 GiB, whichever is larger. A negative number means commitments exceed capacity. Missing capacity, managed limits or observed peaks leave available memory unknown. A manifest plan warns when it omits an unmeasured workload. Move suggestions and rebalance plans skip nodes with incomplete accounting. Sleeping apps keep their limits even when their memory use drops.

## Compare hosts

- For a new stack, omit `node` and use `fk diff -f stack.yaml` or **Show plan → Compare nodes**. Review the choice, alternatives and reasons for rejection. See [placement order](manifest.md#automatic-choice-of-the-node).
- For an existing stack, run `fk placement explain notes` or open the placement comparison on the stack page as an admin. Firekeeper keeps the current host on a manifest update. The comparison checks possible [move destinations](move.md) now. It does not reserve room or start a move.
- Review [suggestions](insights.md) to find unused reservations, CPU pressure and disks that may fill up.

## Placement rules

A cluster admin sets the default and labels in **Resources → Placement** or with these commands.

```sh
fk placement strategy spread
fk node label studio storage=nvme
fk node label studio location=office
```

Use `fk node label studio location=` to remove a label. Use short lowercase names and values with digits or internal hyphens. Labels describe your hardware. Firekeeper takes your word for them.

[Prefer a storage class or require a location](storage.md#choose-storage-for-a-stack) for managed volumes.

Override the default in a manifest. Required labels apply even to a named destination, a move or a replacement after a host loss. Changing a label never relocates a running stack. Restore a required label or edit the rule before the next apply.

```yaml
placement:
  strategy: performance
  require: { storage: nvme }
  prefer: { location: office }
  prefer_with: [cache]
  avoid_with: [media]
```

After [disk, sleep and backup considerations](manifest.md#automatic-choice-of-the-node), each preferred label or neighboring stack counts once. Each neighbor in `avoid_with` subtracts one. A tie uses the selected strategy.

| Strategy | Preference |
| --- | --- |
| `balanced` (default) | Most memory left after limits and host reserve |
| `spread` | Fewest stacks |
| `consolidate` | Most stacks, then the tightest memory fit with known capacity |
| `performance` | Lowest recent CPU usage in ten percentage point bands, with missing readings last |

Remaining ties use memory and node name. View the effective strategy with `fk diff` for a new stack. Saving a strategy changes future decisions only.

[Plan maintenance](maintenance.md) when one host needs to go offline.

## Preview a rebalance

As a cluster admin, run `fk rebalance` or open **Resources → Rebalance → Preview moves**. Override the default for one plan with `fk rebalance --strategy spread`. Nothing moves during a preview.

- **Balanced** relieves hosts with less than 10% available memory.
- **Spread** narrows the gap in stack counts.
- **Consolidate** packs workloads onto occupied hosts with at least as many stacks.
- **Performance** compares recent CPU usage in ten-point bands. A gap of two bands qualifies. Each host appears once so the next decision can use a fresh reading.

Each step shows the interruption, available memory before and after, port changes and estimated data transfer. The controller tries smaller stacks first and accounts for prior moves. It leaves at least 25% memory available at the destination. It skips busy stacks, conflicting stack strategies, incomplete memory data and destinations configured to sleep. The plan flags links that disconnect while a stack moves. It skips a stack with a missing, stopped or offline link target. Normal move checks still apply.

Volume estimates use the latest successful backup. Planning requires a known size, a healthy backup status, an online backup host for directory targets, a current reading for the destination mount or an hourly sample less than three hours old and enough free space after prior copies to leave 10% and at least 10 GB. Data can grow between backups. A preview reserves no space.

One preview considers up to 512 source and destination combinations and lists up to 16 moves. A host can send or receive within a plan. It cannot do both.

## Approve moves

Run `fk rebalance --strategy spread --apply` to preview and confirm, or select **Apply moves** on the preview. Read the destination, available memory and warnings first. A cluster admin must approve the changes. A preview alone never starts them. For noninteractive use, `--apply --yes` accepts the freshly calculated moves.

Wait for an active backup check to finish before planning a move with data. Keep the command running or stay on the page. The client requests one move at a time. The controller checks the stack revision, hosts, placement, previous results, estimates and free memory again. A changed plan, failed move, lost connection or 30-minute wait stops later steps. **Stop after this move** leaves the current move running.

The controller keeps the current move through a restart. Inspect it with `fk move notes` or open the stack. A repeated request with the same ID returns the saved result. After an interruption, review the result and preview a new plan. Completed moves stay in place. Update your manifests with the new node names. See [moving a stack](move.md) for handling old data.

## Plan for host sleep

Open **Resources → Power** in either interface. Run `fk resources --power` or `fk resources --node studio --power` for one host. Review the [host sleep requirements](host-sleep.md) and last wake test on each node. Power planning reads existing records and never suspends or wakes a host.

- The last seven days show recorded sleep and resume counts. Estimated awake time counts hours with a host CPU or memory sample, less overlapping sleep. A partial reading can represent a whole hour. Missing hours add no awake time.
- A host configured for sleep reports current blockers, including active workloads, maintenance and connected users. An idle host still waits for its configured delay. With sleep off, cluster admins see controller prerequisites. Agent checks start when the policy is enabled.
- When always-on apps are the only reported blockers, **Preview consolidation** looks for moves to occupied hosts that stay awake. A plan can leave other work on the source. Review every proposed move and the remaining blockers.
- With at least 72 sampled hours, the extra sleep estimate starts with observed awake time and subtracts one idle delay at the start and after each resume. It assumes the host can be cleared and stays idle. The number describes potential time in the sampled week.
- An app that woke within a minute of at least two host resumes appears with its 14-day P95 wake latency. This timing can help identify recurring activity. Several apps can wake together and a scheduled task can wake the host first.
