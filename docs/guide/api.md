# Read the private API

Use this API to build a status page or inventory from an enrolled computer. For shell scripts, use [CLI JSON and exit codes](command-line.md#in-a-script). The API uses the controller's existing private Connect endpoint on TCP 7443. It needs no extra listener.

For storage, placement, topology, update and recovery reports, use the matching CLI with `--json`. For example, run `fk storage --json` or `fk recovery --json` with the same cluster permissions as the interactive commands. The [client reference](api-reference.md) lists the supported API calls.

## Enroll a viewer

1. Use a separate OS account for the integration. Give it a private home directory and install the matching CLI.
2. On an admin device, run `fk device invite --role viewer`. Send the one-time command privately to the integration account. Keep it out of logs and shell history.
3. Run the join command as the integration account. Compare its fingerprint with `fk device list` on the admin device. Approve only a match with `fk device approve ID FINGERPRINT`.
4. To restrict a viewer to one stack, run `fk grant ID viewer --stack hello`, then `fk revoke-grant ID viewer`. Grants add up. The initial grant covers the whole cluster, so finish this step before starting the integration. For a node use `--node NAME` instead.

Protect the device directory as a credential. The Go client reads the private device key and pinned controller addresses from that directory. It authenticates both peers with TLS 1.3 and HTTP/2. A browser session, invitation or agent key cannot replace the enrolled device. Remove access with `fk device revoke ID`.

## Make a first request

Use Go 1.27.5 or later. From the matching Firekeeper checkout, as the integration account, run the [monitor example](../../examples/monitor/main.go).

```sh
go run ./examples/monitor "${FIREKEEPER_HOME:-$HOME/.config/firekeeper}"
```

Expect the controller version and one line for each visible workload. With only the example stack, the result looks like this.

```text
Controller 0.5.0
hello/web SUMMARY_RUNNING fresh=true
```

In a separate Go module, add the client with `go get github.com/kodykebab/firekeeper/client@v0.5.0`. Import `github.com/kodykebab/firekeeper/client`. Pass the directory to `client.Open`, reuse the client, and defer `Close()`. Opening reads local files. The first call verifies the connection.

## Choose a read

Each method takes a context first and returns a typed protobuf response and an error. See the [generated field and enum reference](api-reference.md) for request paths and response types.

| Go call | What it returns |
| --- | --- |
| `c.WhoAmI(ctx)` | This device, its grants, the authority ID and controller version |
| `c.Nodes(ctx)` | Visible nodes. A stack-only viewer can have an empty node list. |
| `c.Stacks(ctx)` | Visible stacks with their workloads |
| `c.Workloads(ctx, "hello")` | Workloads in the named stack. An empty string selects all visible stacks. |
| `c.Discover(ctx, "node")` | Unmanaged workloads, runtime failures, dependencies and takeover blockers. An empty name lists all visible nodes. |
| `c.Deployments(ctx, id)` | Retained attempts for one workload ID, newest first. Use `w.GetId()` from the workload list. An empty string selects the latest 20 visible attempts across workloads. |

Treat an empty list as an empty view. An absent object can be outside the device's scope. Check `GetFresh()` before interpreting workload state. A stale observation cannot establish current health. Deployment state describes the attempt, and the previous version may still be running.

## Handle errors and updates

Set a deadline on the context. The client also limits each request to 15 seconds. Use `connect.CodeOf(err)` to inspect Connect errors.

| Failure | Action |
| --- | --- |
| Missing or readable-by-others key | Check the account, directory and permissions. |
| Controller key mismatch | Stop. Verify the controller with an admin before enrolling again. |
| `unauthenticated` | Check whether the device was revoked. |
| `permission_denied` | Check approval, role and scope with an admin. |
| `unavailable` or `deadline_exceeded` | Mark the sample stale. Check the private network and retry later with a bounded delay. |

Discovery requires a controller with migration review and a viewer grant on the node. Group containers by node, runtime and Compose project. A project version identifies a complete eligible selection in the current inventory. A container version covers only that container. Check `GetCanAdminister()` separately.

The v0.5 client supports all reads in this table except discovery. Pin the module and controller to matching release versions. Allow new fields and unfamiliar enum values. Check the release notes before upgrading a pre-1.0 client. Writes, streams, browser login and agent protocols are outside this contract.
