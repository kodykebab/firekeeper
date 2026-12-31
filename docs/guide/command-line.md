# Use the command line

`fk --help` lists the commands by topic. `fk apply --help` explains one command.

## Dashboard

`fk` without a command opens a dashboard with apps, nodes, recent events and up to 100 unfinished jobs. Cluster history needs a cluster viewer grant. Use `fk job --unfinished` for the newest 20 pending jobs or `fk job` for recent history. It reads the cluster again every 2 seconds. Apps with a problem come first.

| Key | Effect |
| --- | --- |
| Tab, or 1 to 4 | Change between apps, nodes, events and jobs. |
| ↑ and ↓ | Select a row. |
| Enter and Esc | Open the details, and go back. |
| `l` | Follow the output of the app. |
| `s` | Open a [shell](shell.md) in the app. |
| `a`, `x`, `r` | Start, stop or restart the app. |
| `t` | Try again after a failure. |
| `b` | Go back to the image before the present one. |
| `q` | Close the dashboard. |

The last line shows only the keys that fit the selected app. `fk` asks before it stops or restarts an app.

## Navigate the cluster

In the web UI, choose the search icon or press Ctrl+K (Command+K on Mac) outside text fields, terminals and dialogs. Type a page, node, stack or workload name. Use the arrow keys and Enter to open a result. Escape closes search. The palette opens pages without running changes. The help icon opens the guide for the current section.

The header shows unfinished jobs and unread notifications for cluster viewers. Open the job count to see progress and blockers in Activity. Clear the Jobs filter to see completed operations. The bell shows the latest 100 cluster events. Filter by severity or unread state, then mark one event or all visible events as read. This changes only read markers in the current browser origin and device. A new local port has separate storage. Notification channels keep their own filters.

## Choose the web UI

`fk ui` opens Carbon by default. Carbon follows your system's light or dark theme. Bonfire uses a dark shrine to show cluster health. Both have the same controls. To choose at launch, run one of these commands.

```sh
fk ui --appearance bonfire
fk ui --appearance carbon
```

You can also open **Settings → Appearance** in either UI. Save any edits first. Choose the other interface and confirm **Switch and reload**. The page reloads in the same session. On the Overview page of Bonfire you can pause the animation. Bonfire also respects reduced motion.

`fk ui` remembers your choice on this computer even if the local port changes. A [remote browser](remote-access.md) keeps its own choice in a cookie for one year. Clearing the cookie restores Carbon.

Use `fk ui --no-browser` to print the local link without opening a tab. Treat that link as a credential. Use `--port` to pick a local port.

## Everyday commands

Use the stack name for the whole app or add a workload name to target one service. The examples use the [quick start](quick-start.md#4-run-a-stack) stack.

| Goal | Command |
| --- | --- |
| List workloads and check one in detail | `fk ps`, then `fk show hello/web` |
| Follow a container from the last 50 lines | `fk logs hello/web --tail 50 --follow` |
| Follow cluster activity from the last 10 events | `fk events --limit 10 --follow` |
| Compare capacity and [storage](storage.md) | `fk resources`, then `fk storage` |
| Trace [dependencies](topology.md) | `fk topology stack/hello` |
| Preview [maintenance](maintenance.md) | `fk node drain NODE` |
| Find a [catalog app](apps.md) | `fk app list --search music` |
| Check the public image and [review updates](apps.md#update) | `fk app check hello web`, then `fk app updates` |
| Review [recovery points](backup.md#review-protection) | `fk recovery` |
| Find a recent job and inspect its result | `fk job`, then `fk job ID` |
| Stop or start a service | `fk stop hello/web` or `fk start hello/web` |
| Restart the stack or retry a failed workload | `fk restart hello` or `fk retry hello/web` |
| List volumes, then secret names and versions | `fk volume list` and `fk secret list` |
| Preview a manifest and apply it | `fk diff --file hello.yaml`, then `fk apply --file hello.yaml` |

Press Ctrl-C to end a stream. A restart or a stop followed by a start can replace a container. Keep data on a [volume](manifest.md#volumes).

## In a terminal

`fk` marks each state with a symbol and a color:

| Symbol | Meaning |
| --- | --- |
| ● | It works. |
| ◐ | A change runs. |
| ○ | It is stopped, asleep or replaced. |
| ▲ | It needs your attention. |
| ✗ | It does not work. `fk status` shows the reason and the next step. |

The colors come from the theme of your terminal. Set `NO_COLOR=1` to turn them off.

A command that changes something shows its progress and ends when the change is complete.

- Ctrl-C stops only the display. The change continues, and `fk` prints the command that follows it.
- `--wait=false` returns at once.
- The longest wait is 30 minutes. `--timeout 5m` changes it.
- `fk` does not wait for a node that does not answer. The change starts when the node connects. With `--wait`, `fk` waits for it too.

## In a script

For a Go integration, see the [private read API](api.md).

When the output goes to a pipe or a file, `fk` prints plain text without symbols and colors. `--json` prints JSON.

A command then returns when the change is saved. Only `fk deploy` always waits. Add `--wait` to wait for its end, for 2 minutes or the time of `--timeout`. Add `--yes` to a command that asks a question.

| Exit code | Meaning |
| --- | --- |
| 0 | The command is complete. |
| 2 | The command or its input is wrong, or you answered no. |
| 3 | You have no right to do this, or the state of the cluster does not allow it. |
| 4 | The controller did not answer. After a change, check its result. |
| 5 | The change failed, or it did not end in time. |
| 130 | Ctrl-C ended the command. |

`fk shell` and `fk ssh` end with the exit code of the command that ran there.
