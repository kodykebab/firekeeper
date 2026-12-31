# Suggestions

Open **Overview** or run `fk insights` to see recommendations based on resource use. You decide which changes to apply.

For example, a new workload leaves a node with less than 10% of its memory free after limits. Firekeeper looks for the eligible stack with the lowest combined memory limit that would bring it back to at least 10%. The destination must still have at least 25% free after the move. Review the proposed command and the [move process](move.md) before accepting it.

| Suggestion | When |
| --- | --- |
| A disk is full soon | The disk lost space during the week, and at this rate it is full within 30 days |
| More memory | The system ended a process of the container, because its memory limit is too low |
| More CPUs | The limit `cpus` slowed the container down by a fifth or more, in at least one of 20 hours |
| Longer awake | It woke 24 times a day or more, and one of 20 visitors waited for more than a second |
| Less memory | In at least three days, the container never used half of its limit. By default the suggestion leaves half of the peak as reserve. An admin can choose [another way](#save-more-memory) |
| Move a stack | A move relieves memory pressure. Firekeeper skips hosts set to sleep, disks short on space and nodes that store the stack’s backups |
| Stop when unused | Nobody used a workload with [`idle`](manifest.md#idle-workloads) in the last two weeks, and it still keeps its memory |

To accept a suggestion, [review the proposed change](#review-a-suggestion), edit the [manifest](manifest.md) and run `fk apply`, or run the command shown.

A suggestion for a container only counts hours since its last change. An app that needs much memory once a month can need more than a week shows, so think about its rare jobs before you lower a limit.

## Read the evidence

Open **Resources → Overview → Usage history** or run `fk insights --explain`. For each visible container service, Firekeeper counts completed hours since the latest change, up to a week. CPU use can exceed 100% across multiple cores. P95 is the hourly average at or above 95% of the readings. The highest short memory peak can exceed the busiest hourly average.

Coverage is limited below 72 measured hours, moderate from 72 and high from 144. When both of the last two days have at least 18 readings and coverage is moderate or high, Firekeeper adds the change in daily averages to the most recent average to project tomorrow. Missing readings never count as zero. Treat projections as a trend, especially for scheduled jobs. They never change capacity or reservations.

On Overview, compare the largest available memory budget on any measured online host with the needs of a new workload. Placement still checks storage, labels and other constraints. Follow the links to review suggestions and recovery points. In Bonfire the shrine meters also open Resources or Storage.

In a node or workload chart, expand **Compare earlier and later samples**. Both windows use the same number of intervals from opposite ends of the selected range. An odd middle interval stays out. Compare the counts alongside the means. A gap during sleep or a lost connection can leave one side with less evidence.

## Save more memory

```sh
fk insights memory saving
```

Set the extra room above measured use with `fk insights memory careful --margin 75` or **Settings → Memory suggestions**. The default is 50%. The margin ranges from 10% to 200%. Firekeeper rounds up to 32 MiB, with a floor of 128 MiB. It suggests a reduction only if the new limit is at most half the current limit.

In saving mode, suggestions for less memory count the average use of a container, and not its highest one. More apps fit on a node, but the system can end an app when it needs more for a moment. The suggestion names the peak in this case. `fk insights memory careful` goes back. The page Settings of the web UI has the same choice, and it counts for the whole cluster.

## Review a suggestion

As a stack admin, run `fk insights review notes/web memory`. Substitute `cpu` or `idle` to review processor or idle settings. Add `--apply` to see the current plan and confirm it. For noninteractive use, `--apply --yes` accepts the freshly calculated change. In **Resources → Suggestions** or **Overview**, cluster admins can select **Review suggestion** and then **Apply suggestion**.

Firekeeper builds a draft from the current stack and checks the revision before applying it. Review the setting, warnings and any container replacement. Copy the change to your source manifest so a later apply keeps it. A disk warning needs your investigation. For moves, [compare hosts](resources.md#compare-hosts) first.
