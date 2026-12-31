# Plan cluster resources

Open **Resources** or run `fk resources`. Filter by host with `fk resources --node studio`. You see nodes covered by your grants. A dash means no live sample.

**Used** measures current host memory. **Available** starts from physical capacity and subtracts container limits, VM memory, observed workload commitments and a host reserve of 10% or 1 GiB, whichever is larger. A negative number means commitments exceed capacity. Missing capacity, managed limits or observed peaks leave available memory unknown. Sleeping apps keep their limits even when their memory use drops.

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
