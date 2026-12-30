# Use the command line

`fk --help` lists the commands by topic. `fk apply --help` explains one command.

## Dashboard

`fk` without a command opens a dashboard with the apps, the nodes and the last events. It reads the cluster again every 2 seconds. Apps with a problem come first.

| Key | Effect |
| --- | --- |
| Tab, or 1 to 3 | Change between apps, nodes and events. |
| ↑ and ↓ | Select a row. |
| Enter and Esc | Open the details, and go back. |
| `l` | Follow the output of the app. |
| `s` | Open a [shell](shell.md) in the app. |
| `a`, `x`, `r` | Start, stop or restart the app. |
| `t` | Try again after a failure. |
| `b` | Go back to the image before the present one. |
| `q` | Close the dashboard. |

The last line shows only the keys that fit the selected app. `fk` asks before it stops or restarts an app.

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
