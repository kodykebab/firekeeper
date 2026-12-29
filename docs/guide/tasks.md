# Run a task on a schedule

A **task** is a container that does one job and ends, such as a cleanup, a report or a sync. If an app or a [function](deploy.md#deploy-functions) that you already have can do the job, [call it](#call-an-app-that-already-runs) instead. A task is a workload with `task`:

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

A task cannot have `ports`, `health`, `idle`, `route`, `calls` or `ssh`, and no other workload can depend on it.

## When the node is off

The node keeps the schedule itself, so a task also runs while the controller is off. A run can start up to an hour late, for example after a reboot. After that, Firekeeper skips it.

A [host that sleeps](host-sleep.md) wakes for its next task and stays awake during the run. A task that runs often leaves the host little time to sleep.

On the day when the clocks change, a time can be missing or come twice. Times from 1:00 to 3:00 are at risk in most countries.

## Call an app that already runs

An app can do such a job itself when a request asks for it. `calls` sends a `POST` request without a body at set times, also to a [function](deploy.md#deploy-functions):

```yaml
workloads:
  functions:
    container: { build: { functions: true }, memory: 128Mi }
    idle: { freeze_after: 5m, stop_after: 1h }
    route: { host: tools.local, port: 8080 }
    calls:
      - { path: /cleanup, schedule: "30 3 * * *" }
      - { path: /reports/weekly, schedule: "0 8 * * 1", timeout: 20m }
```

| Key | Default | Meaning |
| --- | --- | --- |
| `path` | Required | The path of the request, without a query. |
| `schedule` | Required | The same expression as for a task. |
| `port` | The port of the route | The port inside the container or VM. A workload without a route needs it. |
| `timeout` | `5m` | How long the answer can take, with the time to wake the workload. |

- A call wakes a workload that sleeps. A workload that is stopped gets no calls.
- A call fails when there is no answer in time, or when the status of the answer is not from 200 to 299. A redirect is a failure too. The next call comes at the next time.
- Firekeeper never sends a call twice. When the node stops during a call, the call counts as failed, although the app may have done its work.
- Calls to one path on one schedule never overlap. A time that comes during a call is skipped.
- The path also answers to everybody who can open the app. Make sure that an additional request does no harm.
- A [preview](deploy.md#preview-a-pull-request) gets no calls.
- A change of `calls` does not restart the workload. A workload can have 16 of them.

A node that is off or asleep treats calls in the same way as tasks.

## See the result

`fk ps` shows `ready` or `failed` with the reason. `fk show notes/cleanup` has the last run, the next one and the last one that Firekeeper skipped. You get a [message](messages.md) when a run fails, and another one when a later run works.

For a workload with `calls`, `fk show` and its page in the web UI have the last call, the next one and the last one that Firekeeper skipped. You get a message when a call fails.
