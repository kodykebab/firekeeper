# Open a shell in a container

`fk shell` runs a program inside a container of Firekeeper, for example to look at a file or to run a database tool. It never opens a shell on the host. For a VM, use `fk ssh`.

## 1. Turn the shell on

The shell is off in a new cluster, because it gives an admin everything that the app can read, also its secrets. An admin of the cluster turns it on, here or on the page Settings of the web UI:

```sh
fk shell-access on
```

`fk shell-access off` turns it off again. Each change is an event. The line `shell: true` in the `controller.yaml` of an older version counts until somebody uses this switch.

## 2. Use it

```sh
fk shell notes/web
fk shell notes/db -- pg_dump notes > notes.sql
```

Without a command you get `bash`, or `sh` when the container has no `bash`. `fk` ends with the exit code of the command. The web UI has the same shell on the page of the workload.

You need the role `admin` for the stack. Your computer must reach TCP port 7444 of the node, because the shell does not go through the controller. A browser on [another device](remote-access.md) needs no such access, because the controller connects for it.

## What happens

- A sleeping container wakes first, and it stays awake while the shell is open.
- Each shell is an event with the name of the device. The event does not contain the command, because a command can hold a secret.
- When the connection ends, the command gets the hangup signal, as with SSH. A program that ignores this signal continues to run. Start it with `nohup` when you want that.
- When you turn the shell off or take the role away, open shells end within about a minute.

## Limits

- The image must contain the program. An image without `sh` has no shell, and Firekeeper cannot end a command in it after a lost connection.
- After a crash of the agent, a command continues to run in the container until the container stops.
- A change in the container is lost when Firekeeper creates a new one, for example for a new version. Only volumes stay.
