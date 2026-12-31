# Explore the cluster

Open **Topology**. Pick a view, then search by name or type. Select a connected item to follow the arrow. Use **Next** to see more than five connections. The address keeps your view and selection. Browser Back retraces the path.

| View | What to look for |
| --- | --- |
| Physical infrastructure | Find the host of a stack, its containers, tasks and VMs. |
| App dependencies | Follow startup requirements and links between stacks. |
| Network connections | Trace a port, browser route or public endpoint to a workload. |
| Storage and backups | Find which apps use a volume and where the backup policy sends it. |
| Resource health | Compare live CPU and memory use with the capacity left after workload limits and host reserves. |

Choose **Workload actions**, **Read logs** or **View metrics** to investigate a problem. The graph refreshes while open. A stack grant shows only that stack. A connection appears when you can see both ends.

A database label comes from a known image name. Tailscale pairing, NetBird listeners, Cloudflare and Funnel routes describe configuration. Check reachability from a client. A backup policy shows intent. Check the [latest recovery point](backup.md) before a move.

## From the CLI

```sh
fk topology
fk topology --view dependencies
fk topology --view network workload/notes/web
fk topology --view storage stack/notes
fk topology --view health host/studio
```

Use the item ID in the first column to focus on one item and its direct connections.
