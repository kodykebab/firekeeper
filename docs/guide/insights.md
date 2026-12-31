# Suggestions

Open **Overview** or run `fk insights` to see recommendations based on resource use. You decide which changes to apply.

For example, a new workload leaves a node with less than 10% of its memory free after limits. Firekeeper looks for the eligible stack with the lowest combined memory limit that would bring it back to at least 10%. The destination must still have at least 25% free after the move. Review the proposed command and the [move process](move.md) before accepting it.

| Suggestion | When |
| --- | --- |
| A disk is full soon | The disk lost space during the week, and at this rate it is full within 30 days |
| More memory | The system ended a process of the container, because its memory limit is too low |
| More CPUs | The limit `cpus` slowed the container down by a fifth or more, in at least one of 20 hours |
| Longer awake | It woke 24 times a day or more, and one of 20 visitors waited for more than a second |
| Less memory | In at least three days, the container never used half of its limit. The suggestion leaves half of the peak as reserve. An admin can choose [another way](#save-more-memory) |
| Move a stack | A move relieves memory pressure. Firekeeper skips hosts set to sleep, disks short on space and nodes that store the stack’s backups |
| Stop when unused | Nobody used a workload with [`idle`](manifest.md#idle-workloads) in the last two weeks, and it still keeps its memory |

To accept a suggestion, change the key in the [manifest](manifest.md) and run `fk apply`, or run the command that it shows.

A suggestion for a container only counts hours since its last change. An app that needs much memory once a month can need more than a week shows, so think about its rare jobs before you lower a limit.

## Save more memory

```sh
fk insights memory saving
```

Suggestions for less memory then count the average use of a container, and not its highest one. More apps fit on a node, but the system can end an app when it needs more for a moment. The suggestion names the peak in this case. `fk insights memory careful` goes back. The page Settings of the web UI has the same choice, and it counts for the whole cluster.
