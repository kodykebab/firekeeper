# Use Firekeeper away from home

The web UI opens on your phone or on another computer, at home and elsewhere. The controller joins your [Tailscale](https://tailscale.com) network, and each browser signs in with a passkey. The address is not public. Only devices in your Tailscale network reach it. [Nodes and computers with `fk`](#3-connect-nodes-and-computers-elsewhere) use the same connection.

You need a Tailscale account and the role `admin`. The free plan is enough.

## 1. Connect the controller

```sh
fk tailnet connect
```

The command shows a link. Open it, sign in to Tailscale and approve the machine `firekeeper`. The command then names each step that is missing in your account, and it ends with the address of the UI, for example `https://firekeeper.example.ts.net`. The web UI has the same action under Settings.

Then turn off the key expiry of this machine in the [list of machines](https://login.tailscale.com/admin/machines). With the expiry, the login ends after 180 days. The UI then opens only with `fk ui`, until you open the new link from `fk tailnet status`.

**Caution:** the certificate puts the name of the machine and of your Tailscale network in a public list. The UI itself stays private.

## 2. Add a phone or a browser

1. Install Tailscale on the device and sign in to the same network.
2. Run `fk device invite --role operator` on your computer. Without `--role`, the device can only read.
3. Scan the QR code, or open the link in the browser of the device. It works once and for 15 minutes.
4. Create the passkey. The device asks for your face, finger or PIN.
5. Compare the fingerprint on both screens. Then approve the device under Settings or with `fk device approve`.

The page opens by itself after the approval. From then on, the passkey signs you in. A sign-in lasts 12 hours and ends when the controller restarts.

Choose [Carbon or Bonfire](command-line.md#choose-the-web-ui) under **Settings → Appearance**. Each browser remembers its own choice.

A browser is a device of its own in `fk device list`. If you lose the phone, [revoke it](security.md#lost-devices) from any other admin device.

## 3. Connect nodes and computers elsewhere

Install Tailscale on the host or the computer and sign in to the same network. Then add it as at home:

- A node: `fk node invite`, as in the [quick start](quick-start.md#3-add-the-host). It can be a server outside your home without an address in your LAN.
- A computer: `fk device invite` and `fk device join`.

Nodes and computers that you added before need no change. They learn the Tailscale address of the controller within seconds, or with the next `fk` command at home. At home they still use the local network.

Firekeeper remembers the Tailscale machine of each node. When the node connects from another machine, the controller refuses it, because somebody may have copied its key. `fk node show NODE` then names the machine and the command that accepts it. You also need this command after you remove a host from your Tailscale network and add it again.

## 4. Disconnect

```sh
fk tailnet disconnect
```

The controller leaves your Tailscale network and forgets its login. The passkeys stay. They work again when the controller returns with the same address.

**Caution:** nodes and computers outside your home network lose the controller. Their workloads continue. After you connect again, they usually find the controller by its name. This needs MagicDNS on their host.

## Use NetBird instead

[NetBird](https://netbird.io) also connects your nodes and your computers with `fk`, and you can host it yourself. Install it on the host of the controller, on each node and on each computer, and connect them to one network. This way was tested only without a real NetBird account, so check that a node connects before you rely on it.

Firekeeper needs no setting. It uses the NetBird interface `wt0` of a Linux host by itself, within a few seconds. Nodes and computers that you added before learn the new address at home. The rules of your NetBird network must let in TCP port 7443 on the controller and TCP port 7444 on the nodes.

For another private network, such as your own WireGuard, or another name of the interface, name the addresses yourself. Add the one of the controller to `listen` in `controller.yaml`, and the one of a node to `listen` in its `agent.yaml`, next to its address in the LAN.

Two things need Tailscale: the web UI in a browser without `fk`, because its passkeys need a certificate, and the check that a node still connects from the same machine. With NetBird, open the UI with `fk ui`.

## Limits

- A Tailscale without its own network interface (`--tun=userspace-networking`) can reach the controller only through its proxy, which Firekeeper does not use.
- A port with `bind: lan` and a [route](routes.md) stay in the local network, unless the route is [public](routes.md#open-an-app-to-the-internet).
- A passkey belongs to one address. When you rename the machine or your Tailscale network, invite each browser again.
- The connection needs about 20 MB more memory on the host of the controller.
- The shell in a browser goes through the controller. `fk shell` and `fk ui` connect to the node themselves.
