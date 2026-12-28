# Open an app in the browser

A route gives an app a name such as `notes.local`. Each browser in your home network can open it, and a [sleeping app](manifest.md#idle-workloads) wakes on a visit.

## 1. Choose a node for the router

One node answers the browsers for all nodes. Choose one that is always on, and give it a fixed address in your home router. Run this on it, with its own address:

```sh
sudo firekeeper-agent-setup router 192.168.1.20
```

This adds `router: 192.168.1.20:80` to `/etc/firekeeper/agent.yaml`, lets the agent use port 80, and restarts the agent. Your workloads continue. If another program already uses port 80, add a port, such as `192.168.1.20:8080`. The addresses of the apps then end in `:8080`.

The other nodes need no setting. The router reaches them on TCP port 7444. A firewall on the router node must let in TCP port 80 and UDP port 5353.

## 2. Add the route

```yaml
workloads:
  web:
    container: { image: ghcr.io/example/notes:1.4, memory: 256Mi }
    route: { host: notes.local, port: 8080 }
    idle: { freeze_after: 10m }
```

`port` is the port of the app inside the container or VM. The container needs no `ports`. Each name belongs to one workload of the cluster.

After `fk apply`, open `http://notes.local`. `fk show STACK/WORKLOAD` and the web UI show the address.

A later change of the route does not restart the app. Only the first route and the removal of the last one can need a new container, because a route [isolates the app](manifest.md#network). `fk apply` shows this before the change.

## Which names work

| Name | What it needs |
| --- | --- |
| `notes.local` | Nothing. The router announces the name in the local network. |
| `notes.home.example` | A DNS record of your own that points to the address of the router |

A name in `.local` has only one part before `.local`. It works on macOS, iOS, Windows 10, Android 12 and their later versions. Linux needs Avahi and `nss-mdns`, which many desktops install. It does not work through a VPN or from another network, because the announcement stays in the local network.

When another device already uses the name, the router does not announce it and writes this to its log. It tries again each minute.

## What a visitor sees

| Page | Meaning |
| --- | --- |
| Nothing here | No route has this name |
| Waking up | The [host of the app](host-sleep.md) sleeps, and the app opens as soon as it answers |
| Did not wake up | The host or the app did not answer within 90 seconds. Load the page again to try once more. |
| Not ready | The app is stopped or blocked, or it did not answer within 30 seconds |
| Not reachable | The node of the app does not answer |
| Gave no answer | The app ended the connection during the request |

## Open an app to the internet

An app is private until its route has a public address. Then everybody on the internet can open it with HTTPS. Your home router needs no open port. The app does not restart, but other containers of its stack can, because they [lose the local network](manifest.md#network). There are two ways:

| | [Tailscale Funnel](#with-tailscale-funnel) | [Cloudflare Tunnel](#with-your-own-domain-through-cloudflare) |
| --- | --- | --- |
| Address | `https://nas.example.ts.net` | `https://notes.example.com` |
| Public apps | Three | As many as you need |
| Your domain | Not needed | Needed, with its DNS at Cloudflare |
| Who can read the traffic | Only your node | Cloudflare too |

Know this before you open an app:

- **Firekeeper adds no login.** Use only an app with its own login, or one that everybody may see. Keep it up to date.
- **Strangers find the address soon.** Public lists of certificates name it. Their visits also wake a sleeping app.
- The app gets the address of the visitor in `X-Forwarded-For`, and `https` in `X-Forwarded-Proto`.

### With Tailscale Funnel

1. Install [Tailscale](https://tailscale.com/download) 1.52 or newer on the node with the router, and connect the node with `sudo tailscale up`.
2. Add `public_port` to the route and run `fk apply`. The plan warns you that the app is public:

   ```yaml
   route: { host: notes.local, port: 8080, public_port: 443 }
   ```

3. Open the port once on the node with the router. If your account does not allow Funnel yet, the command shows a link to turn it on.

   ```sh
   sudo firekeeper-agent-setup public 443
   ```

Within a minute, `fk show STACK/WORKLOAD` and the web UI show the public address, such as `https://nas.example.ts.net`. The first visits can fail for some minutes, until the name and the certificate are ready.

Funnel has three ports, so a cluster can have three public apps:

| `public_port` | Address |
| --- | --- |
| `443` | `https://nas.example.ts.net` |
| `8443` | `https://nas.example.ts.net:8443` |
| `10000` | `https://nas.example.ts.net:10000` |

The certificate puts the name of the node and of your Tailscale network in a public list.

To make the app private again, remove `public_port` and run `fk apply`. The router then cuts the open connections of strangers and answers them with "Nothing here". To close the port too, run `sudo tailscale funnel --https=443 off` on the node.

### With your own domain through Cloudflare

You need a Cloudflare account, and a domain that uses its DNS. The free plan is enough.

1. Create an [API token](https://dash.cloudflare.com/profile/api-tokens) in your Cloudflare profile. Give it the account permission Cloudflare Tunnel Edit and the zone permissions Zone Read and DNS Edit. Limit it to one account and to the domains for your apps.
2. Connect the cluster. The command asks for the token. You can also do this in the web UI under Settings.

   ```sh
   fk cloudflare connect
   ```

3. Install [cloudflared](https://pkg.cloudflare.com) 2025.4.0 or newer on the node with the router. Then run this there once:

   ```sh
   sudo firekeeper-agent-setup cloudflare
   ```

4. Add `public_host` to the route and run `fk apply`. The plan warns you that the app is public:

   ```yaml
   route: { host: notes.local, port: 8080, public_host: notes.example.com }
   ```

Within a minute, `fk show STACK/WORKLOAD` and the web UI show the public address. `fk cloudflare status` shows all names.

- Firekeeper creates one tunnel and one DNS record for each name. When a name already has a record, Firekeeper leaves it alone and shows the problem.
- Use a name directly below your domain, such as `notes.example.com`. The free certificate does not cover `notes.home.example.com`.
- Cloudflare limits the size of an upload, and its terms for the free plan do not allow an app that mainly sends video or other large files.

To make the app private again, remove `public_host` and run `fk apply`. The router cuts the open connections of strangers and refuses new ones, and Firekeeper deletes the DNS record. `fk cloudflare disconnect` deletes the tunnel, all its records and the saved token. Delete the API token in your Cloudflare profile too.

## Limits

- At home, the router speaks HTTP and no HTTPS. Some browser features, such as the camera, work only with HTTPS.
- An app with a route cannot [connect to your local network](manifest.md#network), unless you allow it.
- Firekeeper adds no login. Everybody in your home network can open the app, as with `bind: lan`.
- An open page with a WebSocket keeps the app awake.
- One app gets at most 64 connections at a time from home, and 64 from the internet. More requests wait. One stranger can use up all 64 from the internet.
- The app gets the address of the visitor in the header `X-Forwarded-For`.

The routes work while the controller is offline. When the router node is off, no route works.
