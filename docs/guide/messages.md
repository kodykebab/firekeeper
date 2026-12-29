# Get a message when something fails

Firekeeper sends a message when a node, an app or a backup has a problem, and another one when it works again. It waits two minutes first, so a reboot or an update sends nothing.

An admin of the cluster adds a **channel** here, or on the page Settings of the web UI. Firekeeper sends a first message at once, and saves the channel only when it arrives.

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
- A run of a [task](tasks.md) or a [call](tasks.md#call-an-app-that-already-runs) failed.
- A backup failed, or the newest one is older than two days.
- A disk is full within a week, if it goes on like the last days. You get one message, and another one only after the disk had enough room again.
- An app did not start in the [weekly check of its backup](backup.md#3-check-that-a-backup-works).

You get no message about a host that goes to sleep, or a node with `fk node hold`. `fk status` and `fk events` show the details.

Firekeeper cannot tell you that its controller is off. If the host of the controller fails, no message comes.

## When no message comes

`fk channel list` shows the last message of each channel and the reason of a failure. Firekeeper tries again each minute for a day. `fk channel rm NAME` removes a channel.
