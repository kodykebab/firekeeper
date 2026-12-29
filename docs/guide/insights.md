# Suggestions

Firekeeper looks at the use of the last days and suggests changes. It makes none of them by itself. `fk insights` and the overview of the web UI show them.

| Suggestion | When |
| --- | --- |
| A disk is full soon | The disk lost space during the week, and at this rate it is full within 30 days |
| More memory | The system ended a process of the container, because its memory limit is too low |
| More CPUs | The limit `cpus` slowed the container down by a fifth or more, in at least one of 20 hours |
| Longer awake | It woke 24 times a day or more, and one of 20 visitors waited for more than a second |
| Less memory | In at least three days, the container never used half of its limit. The suggestion leaves half of the peak as reserve |
| Stop when unused | Nobody used a workload with [`idle`](manifest.md#idle-workloads) in the last two weeks, and it still keeps its memory |

To accept a suggestion, change the key in the [manifest](manifest.md) and run `fk apply`.

A suggestion for a container only counts hours since its last change. An app that needs much memory once a month can need more than a week shows, so think about its rare jobs before you lower a limit.
