# Restore a lost controller

Your workloads continue to run while the controller is lost. You need two things to bring the controller back:

- the recovery key that `fk init` showed
- one node or one [backup target](backup.md#after-the-loss-of-everything), because each of them keeps encrypted snapshots of the controller

A snapshot is at most one day old. After a change, the controller makes a new one within about ten minutes. Changes after the last snapshot are lost. Metrics are not in the snapshot.

## 1. Keep the old controller off

Make sure that the old controller cannot start again. Two controllers with the same key confuse your devices.

If you use [remote access](remote-access.md), delete the old machine `firekeeper` in the [list of machines](https://login.tailscale.com/admin/machines) too. Otherwise the new controller gets another name, and the passkeys do not work.

## 2. Get a snapshot

Run this on any node. Without a node, take the file from a [backup target](backup.md#after-the-loss-of-everything).

```sh
sudo firekeeper-agent snapshot export controller.age
```

If you have several nodes, use the newest snapshot. The command prints its time. Copy the file to the new controller host.

## 3. Restore

Install `firekeeper-cli` and `firekeeper-controller` on the new host. Then run:

```sh
sudo fk controller restore controller.age
sudo systemctl enable --now firekeeper-controller
```

The first command asks for the recovery key. This computer becomes an admin device. It also prints the addresses for the next step.

## 4. Reconnect the nodes

The controller tells each node its new address. Check the result with `fk node list`.

If a node stays offline, run this on the node:

```sh
sudo -u firekeeper firekeeper-agent set-controller ADDRESS:7443
```

Run this on your other devices:

```sh
fk controller address ADDRESS:7443
```

The login to Tailscale is not in the snapshot. Run `fk tailnet connect` to get remote access back.

## 5. Resolve differences

A node shows `RECOVERY_HOLD` when it has newer changes than the snapshot. Its workloads continue, but nothing changes until you decide.

```sh
fk node recover NODE
```

The command lists each difference and says what each choice does. Usually the node is right, because it has the newer version:

```sh
fk node recover NODE --keep agent
```

You can choose the other side for one workload:

```sh
fk node recover NODE --keep agent --keep notes/web=controller
```

**Caution:** the version of the controller can remove a container that was created after the snapshot. The list says so. Volume data always stays.

If the command names a secret, set its value again with `fk secret set NAME`.

## Practice

Try steps 2 and 3 once before you need them. A restore on another host does not change your cluster while its controller service is off. Delete the test files afterwards, because they contain the secrets of the cluster.
