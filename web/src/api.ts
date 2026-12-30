import { Code, ConnectError, createClient, type Interceptor } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";

import { BackupService } from "./gen/firekeeper/v1/backup_pb";
import { CatalogService } from "./gen/firekeeper/v1/catalog_pb";
import { type Change, Role } from "./gen/firekeeper/v1/common_pb";
import { DeployService } from "./gen/firekeeper/v1/deploy_pb";
import { AccessService, IdentityService, SecretService } from "./gen/firekeeper/v1/identity_pb";
import { DiscoveryService, MetricsService, NodeService } from "./gen/firekeeper/v1/node_pb";
import { StackService } from "./gen/firekeeper/v1/stack_pb";
import { ChannelService } from "./gen/firekeeper/v1/channel_pb";
import { CloudflareService } from "./gen/firekeeper/v1/cloudflare_pb";
import { GitHubService } from "./gen/firekeeper/v1/github_pb";
import { TailnetService } from "./gen/firekeeper/v1/tailnet_pb";
import { EventService, JobService, WorkloadService } from "./gen/firekeeper/v1/workload_pb";

export async function clusterAdmin() {
  const { device } = await identities.whoAmI({}, deadline());
  return device?.grants.some((grant) => grant.role === Role.ADMIN && !grant.stack && !grant.node) ?? false;
}

const tokenKey = "firekeeper-session";
const callTimeoutMs = 15_000;
const attempts = 3;

const authorize: Interceptor = (next) => (request) => {
  request.header.set("Authorization", `Bearer ${localStorage.getItem(tokenKey) ?? ""}`);
  return next(request);
};

const transport = createConnectTransport({ baseUrl: location.origin, useBinaryFormat: true, interceptors: [authorize] });

export const stacks = createClient(StackService, transport);
export const catalog = createClient(CatalogService, transport);
export const workloads = createClient(WorkloadService, transport);
export const deploys = createClient(DeployService, transport);
export const nodes = createClient(NodeService, transport);
export const discovery = createClient(DiscoveryService, transport);
export const metrics = createClient(MetricsService, transport);
export const jobs = createClient(JobService, transport);
export const events = createClient(EventService, transport);
export const identities = createClient(IdentityService, transport);
export const access = createClient(AccessService, transport);
export const secrets = createClient(SecretService, transport);
export const tailnet = createClient(TailnetService, transport);
export const backups = createClient(BackupService, transport);
export const cloudflare = createClient(CloudflareService, transport);
export const github = createClient(GitHubService, transport);
export const channels = createClient(ChannelService, transport);

/** Exchanges the code in the link of `fk ui` for the session of this browser. */
export async function openSession(): Promise<void> {
  const code = new URLSearchParams(location.hash.slice(1)).get("code");
  if (!code) return;
  history.replaceState(null, "", location.pathname);
  const response = await fetch("/session", { method: "POST", body: JSON.stringify({ code }) });
  if (response.ok) localStorage.setItem(tokenKey, (await response.json()).token);
}

/** Saves the appearance beside the device key of fk ui. */
export async function saveAppearance(value: string) {
  const response = await fetch("/appearance", {
    method: "POST",
    headers: { Authorization: "Bearer " + (localStorage.getItem(tokenKey) ?? "") },
    body: value,
    signal: AbortSignal.timeout(callTimeoutMs),
  });
  if (response.status !== 204) throw new Error("Could not save the appearance. Check that fk ui is running and can write its settings.");
}

/** Opens the terminal of a container. A browser cannot add a header to a WebSocket, so the session is a protocol name. */
export function terminalSocket(workloadId: string): WebSocket {
  const socket = new WebSocket(`${location.origin.replace("http", "ws")}/terminal/${workloadId}`, ["firekeeper-terminal", localStorage.getItem(tokenKey) || "none"]);
  socket.binaryType = "arraybuffer";
  return socket;
}

export const deadline = () => ({ timeoutMs: callTimeoutMs });

/**
 * Runs one change of the user. It repeats a call without a reply under the same request ID, so
 * the change never applies twice.
 */
export async function change<Result>(call: (change: Pick<Change, "requestId">) => Promise<Result>): Promise<Result> {
  const requestId = crypto.randomUUID();
  for (let attempt = 1; ; attempt++) {
    try {
      return await call({ requestId });
    } catch (error) {
      if (!isUnknown(error)) throw error;
      if (attempt === attempts) {
        throw new Error("The controller did not answer. The change may still have happened. Check the activity before you try again.");
      }
      await new Promise((resolve) => setTimeout(resolve, 1000));
    }
  }
}

const unknownCodes = [Code.Unavailable, Code.DeadlineExceeded, Code.Unknown, Code.Internal];

function isUnknown(error: unknown): boolean {
  return unknownCodes.includes(ConnectError.from(error).code);
}

/** Returns undefined when the role of this device does not allow the call, or when the controller is too old for it. */
export async function ifAllowed<Result>(call: Promise<Result>): Promise<Result | undefined> {
  try {
    return await call;
  } catch (error) {
    if (isForbidden(error) || ConnectError.from(error).code === Code.Unimplemented) return undefined;
    throw error;
  }
}

export function messageOf(error: unknown): string {
  return error instanceof ConnectError ? error.rawMessage : String(error instanceof Error ? error.message : error);
}

export function isForbidden(error: unknown): boolean {
  return ConnectError.from(error).code === Code.PermissionDenied;
}

export function isSignedOut(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unauthenticated;
}
