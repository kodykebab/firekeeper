# Let a host sleep

A host that nobody uses can suspend itself to save power. A visit to one of its apps wakes it again, which takes some seconds. This is off until you turn it on for a node.

Review [power history and consolidation plans](resources.md#plan-for-host-sleep) before changing a policy.

Firekeeper wakes a host with a Wake-on-LAN packet. Not every computer supports this, and some do not wake from every sleep. So a host may sleep only after a test on it passed.

## What you need

- A second node in the same network that is always on. It sends the packet. The computer with the [router](routes.md) is a good choice.
- A network cable at the host that sleeps. Wi-Fi rarely works.
- Wake-on-LAN in the firmware of that host. Its name there is often "Wake on LAN" or "Power on by PCI-E".

These hosts cannot sleep, because the cluster needs them: the one with the controller, the one with the router, the one that keeps the images of [deployed apps](deploy.md), and one that keeps [backups](backup.md) of a stack.

## 1. Prepare the host

Run this on the host that sleeps:

```sh
sudo firekeeper-agent-setup sleep
```

It lets the agent suspend the host, turns on Wake-on-LAN for the network card before each sleep, and lets the clock of the host wake it. If your network card is behind a bridge, name the card: `sudo firekeeper-agent-setup sleep enp3s0`.

## 2. Test it

Stay near the host for the first test.

```sh
fk node test-wake attic
```

The host sleeps for about half a minute, and everything on it stops for that time. If no packet wakes it, its clock does so 3 minutes after the start. If the clock fails too, switch the host on yourself.

Test again after you change the network card, because Firekeeper then forgets the old test.

## 3. Choose the time

```sh
fk node sleep-after attic 30m
```

The host now sleeps when nothing needed it for 30 minutes. The shortest time is 5 minutes. `off` instead of the time keeps the host awake.

An app without [`idle`](manifest.md#idle-workloads) never sleeps, so its host does not sleep either. The same is true for each container and VM that Firekeeper does not manage. Name the ones that may stop with the host:

```sh
fk node sleep-after attic 30m --ignore pihole,backup-vm
```

The page of the node in the web UI has the same actions.

## What keeps a host awake

`fk node show attic` lists the reasons. These things keep a host awake:

- An app that runs, a build, a backup, a restore, or a backup, a [task or a call](tasks.md) in the next 10 minutes
- An open `fk forward`, `fk ssh`, `fk shell` or `fk logs -f`
- A person who is logged in, or a program that asked the system not to sleep
- `fk node hold`, and a problem of the node
- A lost connection to the controller, or no other node that could wake the host

## What wakes it

- A visit to one of its apps. The router sends the packet itself, so this also works without the controller. After 3 seconds the browser shows a page that says so, and then opens the app by itself. A program that calls the app waits for up to 90 seconds instead.
- A change of its apps, `fk deploy`, `fk forward`, `fk ssh`, `fk shell`, `fk keep-awake` and `fk upgrade`
- The next backup, task or call, through the clock of the host
- `fk node wake attic`, also when you suspended the host yourself

A [public app](routes.md#open-an-app-to-the-internet) gets visits from strangers and bots. Each one can wake the host.

## When a host does not wake

Firekeeper sends packets for 90 seconds. Then `fk status` shows the node as unreachable, and you get a [message](messages.md) if you set up a channel. Switch the host on, then check:

1. The cable and the Wake-on-LAN setting in the firmware. Some computers turn it off after a power cut.
2. `sudo ethtool enp3s0 | grep Wake-on` on the host. The last line must contain `g`.
3. `fk node test-wake attic`

If it stays unreliable, turn it off with `fk node sleep-after attic off`.
