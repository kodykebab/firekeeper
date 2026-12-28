# Use the web UI on any device

The web UI opens on your phone or on another computer, at home and elsewhere. The controller joins your [Tailscale](https://tailscale.com) network, and each browser signs in with a passkey. The address is not public. Only devices in your Tailscale network reach it.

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

A browser is a device of its own in `fk device list`. If you lose the phone, [revoke it](security.md#lost-devices) from any other admin device.

## 3. Disconnect

```sh
fk tailnet disconnect
```

The controller leaves your Tailscale network and forgets its login. The passkeys stay. They work again when the controller returns with the same address.

## Limits

- Only the web UI uses this connection. Agents and `fk` still need the local network, or a VPN of your own.
- A passkey belongs to one address. When you rename the machine or your Tailscale network, invite each browser again.
- The connection needs about 20 MB more memory on the host of the controller.
- The shell in a browser goes through the controller. `fk shell` and `fk ui` connect to the node themselves.
