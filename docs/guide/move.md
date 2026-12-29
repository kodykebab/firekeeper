# Move a stack to another node

Firekeeper moves the containers of a stack and their data. The data travels through the [backup target](backup.md) of the stack, so a stack with volumes needs one. Both nodes must be online.

```sh
fk move notes --to attic
```

The command shows the new places and asks before it starts. `fk move notes` shows the state of the last move. The page of the stack in the web UI has the same action.

1. Firekeeper backs up the stack while its apps run.
2. The apps stop, and a second backup copies the last changes. This one is short.
3. The new node restores the backup. This takes the most time, and the apps are off.
4. The apps start on the new node.

If a step fails, or an app does not become healthy, the stack returns to its old node with its old data. A change that an app made on the new node in the meantime is then lost. When the new node goes offline while the apps start, Firekeeper waits for it, because an app must never run on two nodes.

Nobody can change the stack during the move.

## After the move

- Write the new node into your manifest, or get a new manifest with `fk export notes`. A manifest without `node` needs no change. Each volume is now a [volume without a directory](manifest.md), which the agent creates.
- The old data stays on the old node. The command and the page of the stack name its directory. Delete it when you no longer need it.
- [Routes](routes.md) follow by themselves. A published port has the address of the new node.

## What cannot move

- A VM, and a [container that Firekeeper took over](adopt.md)
- An app that was built for another kind of processor
- A volume that the backups leave out. It starts empty on the new node

After the loss of a host, [restore the stack](backup.md#move-an-app-after-the-loss-of-a-host) on another node instead.
