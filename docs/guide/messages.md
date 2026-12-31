# Get a message when something fails

Firekeeper sends a message when a node, an app or a backup has a problem, and another one when it works again. It waits two minutes first, so a reboot or an update sends nothing.

An admin of the cluster adds a **channel** here, or on the page Settings of the web UI. Firekeeper sends a first message at once, and saves the channel only when it arrives.

## Choose what goes to each channel

New channels receive everything unless you set a filter. Existing channels keep their settings when you upgrade. In the web UI open **Settings → Connections → Messages**. Choose **Filter** beside a channel. You can also choose the filter when you add a channel.

```sh
fk channel filter phone --errors-only --category nodes,deployments --stack shop
fk channel filter mail --category backups
fk channel list
fk channel filter mail --all
```

The phone gets node errors across the cluster and deployment errors for `shop`. Mail gets backup failures and warnings for every stack. The last command restores all messages for mail.

- **Severity.** Disk forecasts and backups older than two days are warnings. Other problems are errors. Use `--errors-only` to leave out warnings.
- **Categories.** Choose `nodes`, `storage`, `workloads`, `deployments`, `backups`, `updates` or `tasks`. Storage covers disk forecasts. Deployments covers GitHub problems. Tasks includes scheduled calls.
- **Stacks.** Use exact stack names. With a stack list, the channel skips cluster alerts unless you select `nodes` or `storage` along with a stack category. A node or a disk belongs to no stack.
- Repeat `--category` or `--stack`, or separate names with commas. Each edit replaces the whole filter. Clear all fields in the UI to receive everything.

You can use the same filter flags with any `fk channel set` command. Without those flags a replacement keeps its filter. Use a new name for a different destination while messages or recoveries are pending. A filter edit needs no credentials and sends no test.

The `updates` category sends a message when a registry check finds a different candidate and when an update completes or fails. The controller queues these events immediately. With `--errors-only`, only failures reach that channel.

Firekeeper chooses recipients when a problem lasts two minutes. It groups only the problems that match each channel. A filter change leaves queued messages alone. The same recipients hear about recovery even after a restart. A disk forecast has no recovery message. Removing a channel also removes its queued messages and pending recoveries.

## On your phone with ntfy

[ntfy](https://ntfy.sh) is an app for phones and a server, which you can also run yourself.

1. Choose a topic with a long random name. Everybody who knows the name of a topic on `ntfy.sh` can read its messages.
2. Subscribe to the topic in the app.
3. Add the channel. The command asks for the URL, such as `https://ntfy.sh/fk-8c1fh2m0qz`:

   ```sh
   fk channel set ntfy phone
   ```

If your server needs an access token, write it to a file and add `--token FILE`.

## To Gotify, Discord, Telegram or email

Each command asks for the secret and reads it from the terminal, or from standard input.

| Service | Command | Secret |
| --- | --- | --- |
| Gotify | `fk channel set gotify phone --url https://gotify.example.com` | Token of an app, from the page Apps |
| Discord | `fk channel set discord team` | URL of a webhook, from the settings of the Discord channel |
| Telegram | `fk channel set telegram phone --chat 123456789` | Token of a bot, from `@BotFather` |
| Email | `fk channel set email mail --server smtps://smtp.example.com --from home@example.com --to me@example.com` | Password of the mail account |

- **Telegram:** send a message to your bot first, because a bot cannot start a chat. The page `https://api.telegram.org/bot<TOKEN>/getUpdates` then shows the ID of the chat.
- **Email:** `smtps://` uses TLS from the start, on port 465. `smtp://` uses port 587 and switches to TLS when the server offers it. Firekeeper never sends a password without TLS. Add `--user NAME` if the login is not the address of the sender. Many mail services need an app password. An empty password means no login, such as for a mail server at home.

## To another service with a webhook

```sh
fk channel set webhook home
```

The service gets a POST request:

```json
{
  "id": "0b0e8f0a-6d0c-4f0e-9a53-5a3c1d0f7f11",
  "time": "2026-12-29T03:12:00Z",
  "title": "The backup of notes failed",
  "text": "The backup of notes failed.\nRun `fk status` for the details.",
  "problems": [{ "name": "The backup of notes", "text": "failed", "stack": "notes" }]
}
```

`solved` has the same form as `problems` and lists what works again. A message can arrive twice with the same `id`. The service must answer with a status from 200 to 299. `--token FILE` adds the header `Authorization: Bearer`.

## What you hear about

- A node does not answer, or it cannot manage its containers.
- An app is blocked, unhealthy, or has no volume.
- A GitHub deployment failed or Firekeeper cannot read the repository.
- A run of a [task](tasks.md) or a [call](tasks.md#call-an-app-that-already-runs) failed.
- A backup failed, or the newest one is older than two days.
- A disk is full within a week, if it goes on like the last days. You get one message, and another one only after the disk had enough room again.
- An app did not start in the [weekly check of its backup](backup.md#3-check-that-a-backup-works).

You get no message about a host that goes to sleep, or a node with `fk node hold`. `fk status` and `fk events` show the details.

Firekeeper cannot tell you that its controller is off. If the host of the controller fails, no message comes.

## When no message comes

`fk channel list` shows the last message of each channel and the reason of a failure. Firekeeper tries again each minute for a day. `fk channel rm NAME` removes a channel.
