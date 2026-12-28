# Run a task on a schedule

A **task** is a container that does one job and ends, such as a cleanup, a report or a sync. It is a workload with `task`:

```yaml
workloads:
  cleanup:
    container:
      image: ghcr.io/example/notes:1.4
      command: [notes, cleanup, --older-than, 30d]
      memory: 256Mi
    depends_on: { db: healthy }
    task: { schedule: "30 3 * * *", timeout: 20m }
```

| Key | Default | Meaning |
| --- | --- | --- |
| `schedule` | None | A cron expression with five fields: minute, hour, day of the month, month and day of the week. `@hourly`, `@daily`, `@weekly` and `@monthly` work too. Without a schedule, the task runs only on request. |
| `timeout` | `1h` | A run that takes longer gets a stop request and counts as failed. |

The times are in the time zone of the node. [crontab.guru](https://crontab.guru) explains an expression.

`fk run notes/cleanup` starts a run at once. The web UI has the button **Run now**.

## What happens in a run

- Each run gets a new container, so files outside a volume do not stay. The container of the last run remains until the next one, and `fk logs notes/cleanup` shows its output.
- A task wakes the [idle workloads](manifest.md#idle-workloads) in `depends_on` and waits until they are ready.
- A run fails when its command ends with a status other than 0. It does not start again before its next time.
- Two runs of a task never overlap. A time that comes during a run is skipped.
- The node counts the memory of the task all the time, so a run always has room.

A task cannot have `ports`, `health`, `idle`, `route` or `ssh`, and no other workload can depend on it.

## When the node is off

The node keeps the schedule itself, so a task also runs while the controller is off. A run can start up to an hour late, for example after a reboot. After that, Firekeeper skips it.

A [host that sleeps](host-sleep.md) wakes for its next task and stays awake during the run. A task that runs often leaves the host little time to sleep.

On the day when the clocks change, a time can be missing or come twice. Times from 1:00 to 3:00 are at risk in most countries.

## See the result

`fk ps` shows `ready` or `failed` with the reason. `fk show notes/cleanup` has the last run, the next one and the last one that Firekeeper skipped. You get a [message](messages.md) when a run fails, and another one when a later run works.
