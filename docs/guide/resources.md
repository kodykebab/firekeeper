# Plan cluster resources

Open **Resources** or run `fk resources`. Filter by host with `fk resources --node studio`. You see nodes covered by your grants. A dash means no live sample.

**Used** measures current host memory. **Available** starts from physical capacity and subtracts container limits, VM memory, observed workload commitments and a host reserve of 10% or 1 GiB, whichever is larger. A negative number means commitments exceed capacity. Missing capacity, managed limits or observed peaks leave available memory unknown. Sleeping apps keep their limits even when their memory use drops.

## Compare hosts

- For a new stack, omit `node` and use `fk diff -f stack.yaml` or **Show plan → Compare nodes**. Review the choice, alternatives and reasons for rejection. See [placement order](manifest.md#automatic-choice-of-the-node).
- For an existing stack, run `fk placement explain notes` or open the placement comparison on the stack page as an admin. Firekeeper keeps the current host on a manifest update. The comparison checks possible [move destinations](move.md) now. It does not reserve room or start a move.
- Review [suggestions](insights.md) to find unused reservations, CPU pressure and disks that may fill up.
