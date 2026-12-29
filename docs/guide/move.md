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

- A VM
- A container that Firekeeper took over, until you [turn it into a normal one](adopt.md#turn-them-into-normal-stacks)
- An app that was built for another kind of processor
- A volume that the backups leave out. It starts empty on the new node

## After the loss of a host

A host that does not answer is usually asleep or offline, and its apps can still run. Firekeeper therefore leaves a stack where it is. For a stack with data, [restore the backup](backup.md#move-an-app-after-the-loss-of-a-host) on another node.

A stack without data can start again by itself:

```yaml
name: search
replace_on_unreachable: true
workloads:
  web:
    container: { image: docker.io/searxng/searxng:latest, memory: 512Mi }
```

When the node does not answer for 5 minutes, Firekeeper starts the stack on the [best other node](manifest.md#automatic-choice-of-the-node). These rules apply:

- Two copies can run at the same time, because the lost host can still work without a connection. When it is back, it deletes its copy. `fk status` and the page of the stack show where an old copy can still run.
- The stack stays on the new node. `fk move` brings it back.
- The new node must be online for 5 minutes, so a short failure of your network moves nothing.
- A host that announced its sleep, or that has a hold from `fk node hold`, is not lost.
- An app from `fk deploy` needs the node that keeps the images.
- The stack can have no `node`, no volume, no VM and no existing container. A task can run twice.
- Only an admin of the cluster can switch this on, because the stack can then run on every node.

When no node can take the stack, `fk events` says why, and Firekeeper continues to try.
