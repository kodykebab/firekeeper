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
| Not ready | The app is stopped or blocked, or it did not answer within 30 seconds |
| Not reachable | The node of the app does not answer |
| Gave no answer | The app ended the connection during the request |

## Limits

- The router speaks HTTP and no HTTPS. Some browser features, such as the camera, work only with HTTPS.
- An app with a route cannot [connect to your local network](manifest.md#network), unless you allow it.
- Firekeeper adds no login. Everybody in your home network can open the app, as with `bind: lan`.
- An open page with a WebSocket keeps the app awake.
- One app gets at most 64 connections at a time. More requests wait.
- The app gets the address of the visitor in the header `X-Forwarded-For`.

The routes work while the controller is offline. When the router node is off, no route works.
