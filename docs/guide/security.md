# Security limits

This page says what Firekeeper protects and what it does not.

## Rights on a host

The agent runs as the user `firekeeper`. Its rights depend on the runtime:

| Setup | What a person who controls the agent can do |
| --- | --- |
| `firekeeper-agent-setup podman` | Everything that the user `firekeeper` can do |
| `firekeeper-agent-setup docker` | Everything that root can do on this host |
| With `libvirt` | Everything that root can do on this host |

Use rootless Podman when you can.

`firekeeper-agent-setup sleep` also lets the user `firekeeper` suspend the host, and wake it with a timer.

An admin of the cluster decides which images run and which directories they get. With Docker, an admin therefore has the same power as root on each node.

`fk deploy` runs the commands of a Dockerfile, or of the [buildpacks](deploy.md#deploy-without-a-dockerfile) and the scripts of the app, in containers on the node that builds. They can reach your LAN and the internet, also when the app itself is isolated. Deploy only source that you trust.

Each step of a build with buildpacks has its own container without extra rights, and none of them reaches the container runtime. Only the last step can save the image, and only in the registry of Firekeeper. This step runs nothing of the app.

With a [repository](deploy.md#deploy-from-github), everybody who can push to its branch can run commands on your nodes and change the app. Protect the branch on GitHub. With [pull request tests](deploy.md#test-a-pull-request), anyone who can push to a branch of that repository can run code in a test container with internet access. Keep secrets out of the repository and test settings. With [previews](deploy.md#preview-a-pull-request), everybody who can push to any branch can run commands there, but a preview gets no data and no secret of the stack.

Limit the GitHub token to the repositories of your apps. Follow the [permission table](deploy.md#deploy-from-github). Reading source, testing pull requests, creating previews and waiting for checks use read-only access. Only publishing results needs **Commit statuses** with **Read and write**. The controller keeps the token encrypted and sends it only to GitHub.

## Who can read secrets

- The API and the web UI never show a secret value.
- The controller encrypts secrets in its database, but the key is in the same state directory. A person who can read `/var/lib/firekeeper-controller` can read all secrets.
- The agent saves the secrets of its own workloads, so that it can start them without the controller. A person with root access to a node can read the secrets of that node.
- A secret in `env` is visible to everyone who can inspect the container. A secret file is safer, because the inspection shows only its path.
- A person with a [shell](shell.md) in a container can read the secrets of its app.
- An app can print its secrets. Logs therefore need the operator role.

## Snapshots

Each node keeps the last five snapshots of the controller. They contain every secret and the key of the controller. They are encrypted, and only the recovery key or the controller key opens them. A person with the recovery key and one snapshot can take over the cluster.

## Backups

- The node of a stack encrypts its [backups](backup.md). The node, server or service that keeps them cannot read them, but it can delete them.
- Each stack has its own key. A node gets only the keys of its own stacks, and the keys of a restore into one of its directories.
- The nodes with the stacks get the access to an S3 or SFTP target. A person who controls such a node can delete all backups there, also those of other stacks. Use a bucket and a user that hold nothing else.
- A target also holds a snapshot of the controller, and only the recovery key or the controller key opens it.
- A short-lived container reads the files of the volumes for a backup. It mounts them read-only. Its rights go only as far as reading each file and setting owners and modes.
- An admin of a node can restore a backup into any empty directory of this node.

## Messages

A [message about a failure](messages.md) contains the names of nodes, stacks and workloads, and the reason. It contains no output of an app. The controller encrypts the URL and the token of a channel and never shows them. The service behind the channel can read the messages.

## Network

- The controller listens on port 7443, and the agent listens on port 7444. Both refuse a public address.
- Each connection uses mutual TLS with the keys that you approved at enrollment. Compare the fingerprint before you approve a node or a device.
- With [remote access](remote-access.md), the controller also serves the web UI on port 443 and the API on port 7443 inside your Tailscale network. The host itself does not open port 443. On a node with Tailscale, the agent also listens on port 7444 of the Tailscale address. Each person in your Tailscale network can load the sign-in page, and only an approved passkey opens the UI.
- For this connection, the Tailscale library opens one UDP port on all addresses of the host. It accepts only encrypted packets of your Tailscale network. The library does not ask your router to open a port.
- Tailscale controls which machines are in your network, and its servers see which machines connect. They do not see the content. Without a passkey or an approved key, access to your Tailscale account does not give access to Firekeeper.
- Through Tailscale, the key of a node works only on the [machine that used it first](remote-access.md#3-connect-nodes-and-computers-elsewhere). In the local network there is no such check.
- A Wake-on-LAN packet has no password. After `firekeeper-agent-setup sleep`, each device in your local network can wake the host, but not suspend it.
- A port of a container is open only on the node, unless the manifest says `bind: lan`.
- A [route](routes.md) opens one port of an app to everybody in your LAN, without a login and without encryption between the browser and the router. The router reaches other nodes with mutual TLS, and it can reach only the ports of routes.
- A route with `public_port` opens this one app to [everybody on the internet](routes.md#open-an-app-to-the-internet). Only an admin of the stack can set it. Root must also open the port on the node with the router.
  - `tailscaled` of this node receives the requests and ends the encryption. Tailscale forwards the encrypted traffic. It cannot read it, but it gives out the names and so decides where they lead.
  - The agent takes these requests on ports 7446 to 7448 of the loopback address. The port alone chooses the app, so a stranger who writes the name of a private app gets the public one. The web UI and the API of Firekeeper are never public.
  - Firekeeper does not stop attacks on the app itself or a flood of requests. An isolated app cannot reach your local network, but a VM or a container with `lan: true` can. The plan names each one in the stack of a public app.
- A route with `public_host` does the same [through Cloudflare](routes.md#with-your-own-domain-through-cloudflare). Root must turn on the tunnel once on the node with the router. After that, an admin of one stack can use any free name in the domains of the API key.
  - Cloudflare ends the encryption, so it can read and change the traffic of these apps, also passwords.
  - The controller keeps the API key encrypted. The key can change the DNS records of its domains, so limit it to the domains for your apps. Only the node with the router gets the token of the tunnel, and this token can only run the tunnel.
  - `cloudflared` runs as its own system service with a user of its own. It reaches public addresses and one socket of the router, and no private address of the host or your local network. The router accepts only names from `public_host` there. So a person who takes over the Cloudflare account reaches your public apps, but no private app and no other device.
- The runtime of each node gets the images of `fk deploy` on port 7445 of the loopback address. The port needs a password that only the agent knows. It changes with each start of the agent.
- A container with `build` or `route`, and each container in the stack of a public app, cannot [connect to your local network](manifest.md#network), unless the manifest says `lan: true`. All other containers can.
- The isolation covers private addresses. A device with a public address in your home network stays reachable, as any address on the internet.
- An isolated app reaches the other containers of its stack, and the port of each [link](manifest.md#links). In a stack with a public app, link only to what this app needs. In the stack of a public app, these containers are isolated too. In a private stack, a container without `build` and `route`, such as a database, can reach your LAN. A person who controls the app and then the database gets that far.
- With Docker, the isolation is a set of firewall rules. The agent loads them before each start of an isolated container and again every 30 seconds. With rootless Podman, the container has no route to these addresses. Start isolated containers only through Firekeeper: `podman start` on the host leaves the routes open.

## Releases

The checksums of each release have a signature. The key for it is in no package, and each `fk` contains the public part. `fk upgrade` refuses a package that does not fit, also when it comes from GitHub. The first `fk` cannot check itself, so [check it by hand](quick-start.md#1-install). The signature does not cover the container image of the controller.

## Approve invitations

Compare the fingerprint on the joining machine with the one on the admin device. Both `fk node invite` and `fk device invite` accept `--without-approval`. This skips the fingerprint check and lets whoever receives the invitation join directly. Keep the default approval step when sharing an invitation.

## Lost devices

Run `fk device revoke` on another admin device. The controller refuses new calls of the lost device at once and ends its open streams within 60 seconds. An agent closes the open tunnels of this device when it next hears from the controller. A ticket for a new tunnel is valid for 60 seconds. For a phone, also remove its passkey from your passkey manager, and remove the phone from your Tailscale network.

## Roles

| Role | Can do |
| --- | --- |
| `viewer` | See state, events and metrics |
| `operator` | Also start, stop, restart, retry, roll back, back up, check a backup, read logs, and use `fk ssh` and `fk forward` |
| `admin` | Everything. `fk shell` works only after an admin of the cluster [turns it on](shell.md). |

`fk grant DEVICE ROLE` gives a role for the whole cluster. Add `--node` or `--stack` to limit it.
