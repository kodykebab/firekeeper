import { create, type DescMethodServerStreaming, type DescMethodUnary, fromBinary, type MessageInitShape, type MessageShape, toBinary } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { test, type Page, type Route } from "@playwright/test";

import { CatalogService, UpdateState } from "../src/gen/firekeeper/v1/catalog_pb";
import { Connectivity, DesiredState, ObservedState, Role, Summary, WorkloadKind } from "../src/gen/firekeeper/v1/common_pb";
import { DeployService, DeployState } from "../src/gen/firekeeper/v1/deploy_pb";
import { AccessService, IdentityService, SecretService } from "../src/gen/firekeeper/v1/identity_pb";
import { DiscoveryService, InsightKind, MemorySuggestions, MetricsService, NodeService } from "../src/gen/firekeeper/v1/node_pb";
import { MoveState, PlannedChange, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { BackupAction, BackupFileKind, BackupService } from "../src/gen/firekeeper/v1/backup_pb";
import { ChannelKind, ChannelService } from "../src/gen/firekeeper/v1/channel_pb";
import { CloudflareService } from "../src/gen/firekeeper/v1/cloudflare_pb";
import { GitHubService } from "../src/gen/firekeeper/v1/github_pb";
import { TailnetService, TailnetState } from "../src/gen/firekeeper/v1/tailnet_pb";
import { EventService, JobService, JobState, WorkloadService } from "../src/gen/firekeeper/v1/workload_pb";

const services = [StackService, WorkloadService, DeployService, NodeService, DiscoveryService, MetricsService, JobService, EventService, IdentityService, SecretService, AccessService, TailnetService, CloudflareService, GitHubService, ChannelService, BackupService, CatalogService];

export type Condition = "fresh" | "stale" | "blocked" | "empty";

type Answer = (request: unknown) => unknown;

/** A lost reply: the controller did the work, but the browser never hears about it. */
export const lost = Symbol("lost");

export class Refusal {
  constructor(
    readonly code: string,
    readonly message: string,
    readonly status = 400,
  ) {}
}

/** Answers the calls of the UI in the browser, so a test can choose every state. */
export class FakeController {
  readonly requests: { method: string; request: any }[] = [];
  private readonly answers = new Map<string, Answer>();

  on<Method extends DescMethodUnary<any, any>>(
    method: Method,
    answer: (request: MessageShape<Method["input"]>) => MessageInitShape<Method["output"]> | Refusal | typeof lost,
  ) {
    this.answers.set(`${method.parent.typeName}/${method.name}`, answer as Answer);
    return this;
  }

  /** Answers with all messages of a stream. */
  onStream<Method extends DescMethodServerStreaming<any, any>>(method: Method, answer: (request: MessageShape<Method["input"]>) => MessageInitShape<Method["output"]>[] | Refusal) {
    this.answers.set(`${method.parent.typeName}/${method.name}`, answer as Answer);
    return this;
  }

  sent(name: string) {
    return this.requests.filter(({ method }) => method === name).map(({ request }) => request);
  }

  async attach(page: Page) {
    // Vite serves a single index for every route. The Go servers select one of two.
    if (test.info().project.name.startsWith("bonfire-")) {
      await page.route("**/*", (route) => route.request().isNavigationRequest()
        ? route.fulfill({ path: "dist/bonfire/index.html", contentType: "text/html" })
        : route.fallback());
    }
    await page.addInitScript(() => localStorage.setItem("firekeeper-session", "test"));
    await page.route("**/firekeeper.v1.*/*", async (route) => {
      const [service, name] = new URL(route.request().url()).pathname.slice(1).split("/");
      const method = services.find(({ typeName }) => typeName === service)!.methods.find((method) => method.name === name)!;
      const answer = this.answers.get(`${service}/${name}`);
      if (method.methodKind === "server_streaming") return this.stream(route, method, answer);
      if (!answer) return route.fulfill({ status: 501, json: { code: "unimplemented", message: `no answer for ${name}` } });
      const request = fromBinary(method.input, new Uint8Array(route.request().postDataBuffer() ?? []));
      this.requests.push({ method: name, request });
      const reply = answer(request);
      if (reply === lost) return route.abort("connectionreset");
      if (reply instanceof Refusal) return route.fulfill({ status: reply.status, json: { code: reply.code, message: reply.message } });
      const body = Buffer.from(toBinary(method.output, create(method.output, reply as never)));
      return route.fulfill({ status: 200, contentType: "application/proto", body });
    });
  }

  /** The answer to a stream is the list of its messages. */
  private stream(route: Route, method: any, answer?: Answer) {
    const request = fromBinary(method.input, new Uint8Array(route.request().postDataBuffer() ?? []).slice(5));
    this.requests.push({ method: method.name, request });
    const reply = answer?.(request) ?? new Refusal("unimplemented", `no answer for ${method.name}`);
    const messages = reply instanceof Refusal ? [] : (reply as object[]);
    const end = reply instanceof Refusal ? { error: { code: reply.code, message: reply.message } } : {};
    const body = streamOf(messages.map((message) => toBinary(method.output, create(method.output, message))), end);
    return route.fulfill({ status: 200, contentType: "application/connect+proto", body });
  }
}

/** Each part of a stream has a flag and its length in front. The last part has the flag 2 and can hold an error. */
export function streamOf(messages: Uint8Array[], end: object = {}): Buffer {
  const envelope = (flag: number, content: Uint8Array) => {
    const head = Buffer.alloc(5);
    head.writeUInt8(flag);
    head.writeUInt32BE(content.length, 1);
    return Buffer.concat([head, content]);
  };
  return Buffer.concat([...messages.map((message) => envelope(0, message)), envelope(2, Buffer.from(JSON.stringify(end)))]);
}

const minute = 60_000;
const hours = (count: number) => durationFromMs(Math.round(count * 60 * minute));
const ago = (milliseconds: number) => timestampFromMs(Date.now() - milliseconds);
const fingerprint = "SHA256:q1W8s0ZfT6mJ4yP2vKx9RbN7cLdH3uEaG5tYiOoQwXk";

export function clusterIn(condition: Condition): FakeController {
  const empty = condition === "empty";
  const stale = condition === "stale";
  const blocked = condition === "blocked";
  const observation = { fresh: !stale, age: durationFromMs(stale ? 47 * minute : 4_000) };
  const database = {
    id: "w-db", stack: "notes", name: "db", node: "arch", kind: WorkloadKind.CONTAINER, desired: DesiredState.RUNNING, generation: 3n,
    summary: stale ? Summary.UNKNOWN : Summary.RUNNING, image: "docker.io/library/postgres:17", memoryBytes: 512n << 20n, ...observation,
    status: { state: ObservedState.RUNNING, observedGeneration: 3n, converged: true, startedAt: ago(26 * 60 * minute) },
  };
  const web = {
    ...database, id: "w-web", name: "web", image: "ghcr.io/example/notes:1.4", memoryBytes: 256n << 20n, hasSsh: false, url: "http://notes.local", isolated: true,
    publicUrl: blocked ? "" : "https://nas.example.ts.net", publicProblem: blocked ? "Run `sudo firekeeper-agent-setup public 443` on nas." : "",
    summary: stale ? Summary.UNKNOWN : blocked ? Summary.BLOCKED : Summary.RUNNING,
    advice: blocked ? "Read the logs, fix the cause, then run `fk retry`." : "",
    warning: blocked ? "The image keeps data in /data, and no volume of the stack is mounted there." : "",
    status: blocked
      ? { state: ObservedState.CRASHED, observedGeneration: 3n, blocked: true, reason: "CRASH_LOOP", detail: "The container ended 5 times with exit code 1." }
      : database.status,
  };
  const reports = {
    ...database, id: "w-reports", name: "reports", image: "ghcr.io/example/reports:2.0", summary: stale ? Summary.UNKNOWN : Summary.ASLEEP,
    status: {
      ...database.status, state: ObservedState.PAUSED,
      calls: [
        { path: "/reports/daily", schedule: "30 3 * * *", nextAt: ago(-9 * 60 * minute), last: { wantedAt: ago(15 * 60 * minute), finishedAt: ago(15 * 60 * minute), problem: blocked ? "it answered with status 500" : "" } },
        { path: "/cache/refresh", schedule: "*/15 8-18 * * 1-5", nextAt: ago(-14 * minute), missedAt: blocked ? ago(39 * 60 * minute) : undefined },
      ],
    },
    freezeAfter: { seconds: 600n, nanos: 0 }, stopAfter: { seconds: 86_400n, nanos: 0 },
  };
  const deployed = { workloadId: "w-shop", stack: "notes", workload: "shop", node: "arch", actor: "laptop", state: DeployState.SUCCEEDED };
  const versions = [
    { ...deployed, id: "d-3", state: DeployState.FAILED, problem: "the command 'npm run build' returned a non-zero code: 1", at: ago(9 * minute), endedAt: ago(8 * minute) },
    { ...deployed, id: "d-2", image: builtImage("9f2c41d07be3"), at: ago(20 * minute), endedAt: ago(18 * minute), current: true },
    { ...deployed, id: "d-1", image: builtImage("51ab7e90c2d4"), at: ago(3_000 * minute), endedAt: ago(2_998 * minute), canRollBack: true },
  ];
  const shop = {
    ...database, id: "w-shop", name: "shop", image: empty || blocked ? "" : builtImage("9f2c41d07be3"), summary: stale ? Summary.UNKNOWN : blocked ? Summary.BLOCKED : Summary.RUNNING,
    advice: blocked ? "Run `fk deploy` with the source of the app." : "",
    status: blocked ? { state: ObservedState.MISSING, observedGeneration: 3n, blocked: true, reason: "NOT_DEPLOYED", detail: "nobody deployed this app yet" } : database.status,
  };
  const cleanup = {
    ...database, id: "w-cleanup", name: "cleanup", image: "ghcr.io/example/notes:1.4", summary: stale ? Summary.UNKNOWN : blocked ? Summary.FAILED : Summary.READY,
    task: { schedule: "30 3 * * *", timeout: durationFromMs(60 * minute) },
    status: {
      state: ObservedState.STOPPED, observedGeneration: 3n, converged: true,
      task: { nextAt: ago(-9 * 60 * minute), missedAt: blocked ? ago(39 * 60 * minute) : undefined, last: { wantedAt: ago(15 * 60 * minute), startedAt: ago(15 * 60 * minute), finishedAt: ago(14 * 60 * minute), problem: blocked ? "it ran longer than 1h" : "" } },
    },
  };
  const devbox = { ...database, id: "w-devbox", name: "devbox", kind: WorkloadKind.VM, image: "", memoryBytes: 0n, hasSsh: true, sshUser: "dev", sshPort: 22 };
  const workloads = empty ? [] : [database, web, reports, shop, cleanup, devbox];
  const stack = {
    name: "notes", node: "arch", revision: 3n, workloads,
    volumes: [{ name: "notes-db", directory: "/srv/firekeeper/notes-db", filesystemUuid: "3f1c0b52-6a1e-4a6e-9f0e-0d9c5f1b7a11" }],
    links: [{ name: "search", workload: "tools/meilisearch", port: 7700 }, { name: "mail", workload: "office/smtp", port: 25, problem: "this workload does not exist" }],
    move: blocked
      ? { from: "arch", to: "attic", state: MoveState.FAILED, error: "the data did not arrive: the node attic is offline. The stack is back on arch" }
      : { from: "attic", to: "arch", state: stale ? MoveState.COPYING : MoveState.SUCCEEDED, oldDirectories: stale ? [] : ["/srv/old/notes-db"] },
  };
  const arch = {
    id: "n-arch", name: "arch", approved: true, fingerprint, connectivity: stale ? Connectivity.UNREACHABLE : Connectivity.ONLINE,
    ready: !stale && !blocked, reasons: blocked ? ["RECOVERY_HOLD"] : [], lastHeartbeatAge: durationFromMs(stale ? 47 * minute : 4_000),
    agentVersion: "0.1.0", memoryBytes: 32n << 30n, addresses: ["192.0.2.10:7444"], operatingSystem: "Arch Linux", snapshotAt: stale ? undefined : ago(5 * 60 * minute),
    refusedMachine: blocked ? "arch-2.example.ts.net" : "",
    buildLimits: { time: durationFromMs(90 * minute), memoryBytes: 16n << 30n }, defaultBuildLimits: { time: durationFromMs(30 * minute), memoryBytes: 16n << 30n },
    sleep: blocked
      ? { test: { at: ago(3 * minute), problem: "no packet woke the host" } }
      : { after: durationFromMs(30 * minute), ignored: ["pihole"], obstacles: stale ? [] : ["notes/web is not asleep", "ada is logged in"], test: { at: ago(3_000 * minute), took: durationFromMs(7_400) } },
  };
  const waiting = { id: "n-pi", name: "pi", fingerprint, connectivity: Connectivity.UNKNOWN };
  const nodes = empty ? [] : blocked ? [arch, waiting] : [arch];
  const events = empty
    ? []
    : [
        { id: 9n, time: ago(2 * minute), kind: "node.lost", severity: "WARNING", message: "the node does not answer", node: "arch" },
        { id: 8n, time: ago(9 * minute), kind: "workload.changed", severity: "INFO", message: "restart requested", node: "arch", stack: "notes", workload: "web", actor: "laptop" },
      ];
  const job = { workloadId: "w-web", stack: "notes", workload: "web", generation: 3n, kind: "apply", actor: "laptop", createdAt: ago(9 * minute) };
  const jobs = empty
    ? []
    : [
        { ...job, id: "j-2", state: stale ? JobState.WAITING : blocked ? JobState.BLOCKED : JobState.RUNNING, reason: blocked ? "CRASH_LOOP" : stale ? "NODE_OFFLINE" : "" },
        { ...job, id: "j-1", state: JobState.SUCCEEDED, finishedAt: ago(8 * minute) },
      ];
  const copies = [3, 27, 51].map((age) => ({
    id: `backup-${age}`, at: ago(age * 60 * minute), files: 1_204n, sizeBytes: 812n << 20n, volumes: ["notes-db"], dumps: ["db"], target: "usb",
  }));
  const request = { id: "r-1", action: BackupAction.BACKUP, node: "arch", actor: "laptop", createdAt: ago(40 * minute) };
  const stackBackups = {
    stack: "notes", node: "arch", target: "usb", at: "03:00", volumes: ["notes-db"], backups: copies, nextAt: timestampFromMs(Date.now() + 21 * 60 * minute),
    request: { ...request, finishedAt: ago(39 * minute) },
    check: { at: ago(3 * 24 * 60 * minute), backupId: "backup-75", error: blocked ? "db: it is not healthy after 5m" : "" },
    ...(stale && { running: BackupAction.BACKUP, runningSince: ago(minute), request }),
    ...(blocked && { error: "the dump of db: the command ended with status 1: connection refused", failedAt: ago(20 * minute), replacedAt: ago(90 * minute) }),
  };
  const photos = { stack: "photos", node: "arch", volumes: ["library"] };
  const usb = { name: "usb", place: { case: "directory" as const, value: { node: "arch", directory: "/mnt/usb/backups", filesystemUuid: "3f1c0b52" } }, stacks: ["notes"], repositories: 1 };
  const filesOfBackup = {
    top: [
      { name: "dump_files", kind: BackupFileKind.DIRECTORY, modifiedAt: ago(9 * 60 * minute) },
      { name: "notes-db", kind: BackupFileKind.DIRECTORY, modifiedAt: ago(9 * 60 * minute) },
      { name: "manifest.yaml", kind: BackupFileKind.FILE, sizeBytes: 812n, modifiedAt: ago(9 * 60 * minute) },
    ],
    volume: [
      { name: "attachments", kind: BackupFileKind.DIRECTORY, modifiedAt: ago(30 * 60 * minute) },
      { name: "archive-2025.tar", kind: BackupFileKind.FILE, sizeBytes: 3n << 30n, modifiedAt: ago(90 * 24 * 60 * minute) },
      { name: "latest", kind: BackupFileKind.OTHER, modifiedAt: ago(30 * 60 * minute) },
      { name: "notes.db", kind: BackupFileKind.FILE, sizeBytes: 48n << 20n, modifiedAt: ago(9 * 60 * minute) },
    ],
  };
  const missing = (name: string) => new Refusal("not_found", `${name} does not exist`, 404);
  return new FakeController()
    .on(NodeService.method.list, () => ({ nodes }))
    .on(NodeService.method.get, ({ id }) => {
      const node = nodes.find(({ name }) => name === id);
      return node ? { node } : missing(id);
    })
    .on(NodeService.method.recover, () => ({
      outdatedSecrets: ["notes-db-password"],
      differences: [{ workloadId: "w-web", stack: "notes", workload: "web", agentGeneration: 5n, controllerGeneration: 3n, fields: ["image", "memory"] }],
    }))
    .on(StackService.method.list, () => ({ stacks: empty ? [] : [stack] }))
    .on(StackService.method.get, ({ name }) => (name === "notes" ? { stack } : missing(name)))
    .on(StackService.method.export, () => ({ manifest: "apiVersion: firekeeper/v1\nkind: Stack\nname: notes\nnode: arch\n" }))
    .on(StackService.method.plan, () => ({
      stacks: [
        {
          stack: "notes", node: "arch", revision: 3n, warnings: ["web uses a tag, so a later apply with --pull can change it"],
          workloads: [
            { name: "db", change: PlannedChange.NONE },
            { name: "web", change: PlannedChange.UPDATE, replacesContainer: true, fields: ["container.environment", "container.image"], changedVariables: ["LOG_LEVEL"], removedVariables: ["SENTRY_DSN"] },
            { name: "devbox", change: PlannedChange.NOT_IN_MANIFEST },
          ],
        },
      ],
    }))
    .on(StackService.method.apply, () => ({ jobIds: ["j-3"], offlineNodes: stale ? ["arch"] : [] }))
    .on(StackService.method.planMove, () => ({
      from: "arch", revision: 3n, volumes: [{ name: "notes-db", directory: "/var/lib/firekeeper-volumes/notes/notes-db" }], warnings: ["the port 9000 of web then has the address of attic"],
    }))
    .on(CatalogService.method.list, () => ({
      apps: empty
        ? []
        : [
            { name: "memos", category:"Reading",volumes:["memos-data"],companions:["linkding"],architectures:["amd64","arm64"], title: "Memos", description: "Short notes, like a private timeline.", homepage: "https://usememos.com", version: "26.11.3", hasPage: true, memoryBytes: 256n << 20n },
            { name: "postgres",category:"Databases", title: "PostgreSQL", description: "A relational database.", homepage: "https://www.postgresql.org", version: "18.7", memoryBytes: 512n << 20n },
            { name: "friends/wiki", catalog: "friends", title: "Wiki", description: "Pages that everyone at home can edit.", homepage: "https://example.com", version: "1.2.0", hasPage: true, memoryBytes: 128n << 20n },
          ],
    }))
    .on(CatalogService.method.listUpdates, () => ({
      updates: empty || stale
        ? []
        : [
            blocked
              ? { stack: "notes", app: "memos", title: "Memos", from: "26.9.0", to: "26.11.3", state: UpdateState.FAILED, homepage: "https://usememos.com", error: "memos: CRASH_LOOP the workload started five times in ten minutes. The old version and its data are back" }
              : { stack: "notes", app: "memos", title: "Memos", from: "25.2.0", to: "26.11.3", state: UpdateState.AVAILABLE, major: true, homepage: "https://usememos.com" },
          ],
    }))
    .on(CatalogService.method.startUpdate, () => ({}))
    .on(CatalogService.method.listCatalogs, () => ({
      catalogs: empty ? [] : [{ name: "friends", url: "https://example.com/apps.tar.gz", apps: 1, triedAt: ago(5 * 60 * minute), problem: blocked ? "example.com answered with the status 404" : "" }],
    }))
    .on(CatalogService.method.draft, ({ app, stack }) => ({ manifest: `name: ${stack}`, missingSecrets: app === "postgres" ? [`${stack}-postgres-password`] : [], notes: "Another workload of the same stack connects to the host postgres." }))
    .on(WorkloadService.method.list, () => ({ workloads }))
    .on(WorkloadService.method.get, ({ id }) => {
      const workload = workloads.find((workload) => workload.id === id);
      return workload ? { workload, configuration: "container:\n  image: ghcr.io/example/notes:1.4\n  memory: 256Mi\n" } : missing(id);
    })
    .on(WorkloadService.method.listVariables, ({ workloadId }) => ({
      variables: workloadId === "w-cleanup"
        ? []
        : [
            { name: "DATABASE_PASSWORD", secret: "notes-db-password", secretUsers: ["notes/db"] },
            { name: "LOG_LEVEL", value: "info" },
            { name: "PUBLIC_URL", value: "https://notes.example.com" },
          ],
      locked: blocked ? "a preview gets its variables from the stack notes" : "",
    }))
    .on(WorkloadService.method.setVariables, () => ({ jobIds: ["j-6"] }))
    .on(DeployService.method.list, ({ workloadId }) => ({ deploys: (workloadId === "w-shop" || !workloadId) && !blocked && !empty ? (workloadId ? versions : versions.slice(1)) : [], switchWarning: "the old and the new version run together during the switch" }))
    .onStream(DeployService.method.streamDeployLog, () => [{ log: new TextEncoder().encode("Step 4/6 : RUN npm run build\nerror TS2304\n") }])
    .on(DeployService.method.stopDeploy, () => ({}))
    .on(DeployService.method.rollback, ({ image }) => ({ jobIds: ["j-5"], image }))
    .onStream(WorkloadService.method.streamLogs, ({ workloadId }) => [{ data: new TextEncoder().encode(workloadId === "w-web" && blocked ? crashLogs : "18:02:11 ready\n") }])
    .on(WorkloadService.method.keepAwake, () => ({}))
    .on(WorkloadService.method.restart, () => ({ jobIds: ["j-4"] }))
    .on(JobService.method.list, ({unfinishedOnly}) => ({ jobs: unfinishedOnly ? jobs.filter(job=>!("finishedAt" in job)) :jobs }))
    .on(EventService.method.list, () => ({ events }))
    .on(DiscoveryService.method.list, () => {
      const project = {
        node: "arch", kind: WorkloadKind.CONTAINER, state: ObservedState.RUNNING, composeProject: "immich",
        runtime: "docker", fresh: !stale, age: durationFromMs(stale ? 9 * minute : 12_000), canAdminister: true,
        projectVersion: stale || blocked ? "" : "whole-project",
        projectProblem: stale ? "Wait for a new inventory." : blocked ? "The runtime deletes backup when it stops." : "",
        takeoverProblem: stale ? "Wait for a new inventory." : "",
      };
      return {
        workloads: empty ? [] : [
          {
            ...project, id: "arch/docker/immich-server", name: "immich-server", composeService: "server", dependsOn: ["db"],
            image: "ghcr.io/immich-app/immich-server:v2", observed: !blocked, startedAt: ago(3_000 * minute), ports: ["2283/tcp"],
            environmentNames: ["DB_PASSWORD"], memoryLimitBytes: 2n << 30n, runtimeId: "a1", restartPolicy: "always", takeoverVersion: stale ? "" : "server-only",
          },
          { ...project, id: "arch/docker/immich-db", name: "immich-db", composeService: "db", image: "postgres:17", runtimeId: "a2", takeoverVersion: stale ? "" : "db-only" },
          ...(blocked ? [{ ...project, id: "arch/docker/backup", name: "backup", composeService: "backup", image: "backup:1", runtimeId: "a3", takeoverProblem: "The runtime deletes it when it stops." }] : []),
          { id: "arch/libvirt/win11", node: "arch", kind: WorkloadKind.VM, name: "win11", state: ObservedState.STOPPED, runtime: "libvirt", fresh: !stale, age: project.age, canAdminister: true, takeoverProblem: "use the VM UUID in a manifest" },
        ],
        failedRuntimes: blocked ? [{ node: "arch", runtime: "podman (alex)" }] : [],
      };
    })
    .on(MetricsService.method.query, ({ metrics, workloadId }) => ({ series: empty ? [] : metrics.map((metric) => seriesOf(metric, workloadId)) }))
    .on(MetricsService.method.listTopology, ({view})=>empty?{}:{
 items:[{id:"host/arch",name:"arch",kind:"host",state:stale?"unreachable":"online",detail:blocked?"Low memory":"",memoryBytes:8n<<30n,cpuPercent:view==="health"?21:undefined}, {id:"stack/notes",kind:"stack",name:"notes",stack:"notes"},{id:"workload/notes/web",name:"notes/web",kind:"container",stack:"notes",workloadId:"w-web",state:stale?"unknown":"running"},...["music","photos","books","telemetry","files"].map(name=>({name,kind:"stack",stack:name,id:"stack/"+name}))],
 connections:[{source:"stack/notes",relation:"contains",target:"workload/notes/web"},...["notes","music","photos","books","telemetry","files"].map(name=>({source:"host/arch",relation:"hosts",target:"stack/"+name}))]
 })
    .on(MetricsService.method.listStorage, () => ({nodes:empty ? [] : [{node:"arch", fresh:!stale, volumeDirectory:"/srv/volumes", locations:[{name:"cache",storageClass:"fast",directory:"/srv/volumes",mount:"/srv"}], totals:[{stack:"notes",workload:"web",allocatedBytes:1n<<30n,incomplete:blocked||stale}],volumes:[{stack:"notes",volume:"data",directory:"/srv/volumes/notes/data",origin:"Managed",allocatedBytes:stale?undefined:1n<<30n,target:"vault",protection:"Latest backup checked",sameHost:blocked,sameFilesystem:blocked},{stack:"old",volume:"db",directory:"/srv/volumes/old/db",origin:"Previous host after move",retained:true}], devices:[{name:"sda",medium:"solid-state",state:"running",capacityBytes:128n<<30n}],mounts:[{source:"/dev/sda1",directory:"/srv",filesystem:"ext4",readOnly:blocked,totalBytes:128n<<30n,freeBytes:24n<<30n,growthBytesPerDay:blocked?undefined:2n<<30n,daysLeft:blocked?undefined:12n}]}]}))
    .on(MetricsService.method.listResources, ({includePower}) => ({strategy:"balanced",nodes: empty ? [] : [{node:"arch", power:includePower?{state:stale?"Unavailable":"Awake",advice:"Review consolidation",awakeSeconds:72000n,asleepSeconds:50400n,resumes:8,additionalSeconds:36000n,blockers:blocked?["A backup runs"]:[],recurringWakes:["notes/web woke within one minute of 2 host resumes."]}:undefined, online:!stale, capacityBytes:8n<<30n, reserveBytes:1n<<30n, containersBytes:2n<<30n, availableBytes:blocked?undefined:5n<<30n, usedBytes:stale?undefined:3n<<30n, cpuPercent:stale?undefined:14}]}))
    .on(MetricsService.method.listInsights, ({explain}) => ({
      history: explain&&!empty?[{workloadId:"w-web",workload:"notes/web",memory:"P95 84 MiB",cpu:"P95 15%",pressure:"No pressure"}]:[],
      insights: empty
        ? []
        : [
            { kind: InsightKind.DISK_FULL, node: "arch", text: "The disk of /srv is full in about 12 days, if it goes on like this week." },
            { kind: InsightKind.LESS_MEMORY, node: "arch", stack: "notes", workload: "web", workloadId: "w-web", text: "It never used more than 92 MiB of its 512 MiB of memory in 6 days.", change: "container.memory: 160Mi" },
            { kind: InsightKind.MOVE_STACK, node: "arch", stack: "notes", text: "arch has only 512 MiB of memory left after all limits. nas would still have 9216 MiB with this stack.", change: "fk move notes --to nas" },
          ],
    }))
    .on(MetricsService.method.getMemorySuggestions, () => ({ suggestions: stale ? MemorySuggestions.SAVING : MemorySuggestions.CAREFUL }))
    .on(MetricsService.method.listIdle, ({ period }) => ({
      workloads: empty
        ? []
        : [{ workload: reports, asleep: hours(0.82 * Number(period!.seconds) / 3600), awake: hours(0.18 * Number(period!.seconds) / 3600), wakes: blocked ? 0 : 41, ...(!blocked && { wakeP50: durationFromMs(38), wakeP95: durationFromMs(2_140) }) }],
    }))
    .on(TailnetService.method.get, () => ({
      tailnet: {
        fresh: { state: TailnetState.ONLINE, host: "firekeeper.example.ts.net" },
        stale: { state: TailnetState.NEEDS_CERTIFICATE, host: "firekeeper.example.ts.net", problem: "the certificate authority did not answer" },
        blocked: { state: TailnetState.NEEDS_LOGIN, loginUrl: "https://login.tailscale.com/a/0123456789ab" },
        empty: { state: TailnetState.OFF },
      }[condition],
    }))
    .on(GitHubService.method.get, () => ({ connected: !empty }))
    .on(CloudflareService.method.get, () => ({
      cloudflare: {
        fresh: { connected: true, online: true, domains: ["example.com"], names: [{ host: "notes.example.com" }] },
        stale: { connected: true, domains: ["example.com"], names: [{ host: "notes.example.com" }], problem: "Cloudflare does not answer" },
        blocked: { connected: true, domains: ["example.com"], names: [{ host: "www.example.com", problem: "The name www.example.com is not in Cloudflare. A record with that host already exists." }] },
        empty: {},
      }[condition],
    }))
    .on(ChannelService.method.listChannels, () => ({
      supportsFilters: true,
      channels: empty ? [] : [{ name: "phone", kind: ChannelKind.NTFY, host: "ntfy.sh", sentAt: ago(90 * minute), problem: blocked ? "ntfy.sh refused the message: 403 Forbidden" : "" }],
    }))
    .on(BackupService.method.listBackups, ({recovery}) => ({hosts:recovery&&!empty?[{node:"arch"},{node:"new",ready:true}]:[],guide:recovery?"Sample plan":"",snapshot: recovery ? {assessment:"Snapshot within 24 hours",newest:ago(minute)}:undefined, stacks: empty ? [] : [{...stackBackups,protection:{assessment:blocked?"Drill failed":stale?"Operation pending":"Latest point checked",checked:!blocked&&!stale,canDrill:!stale,retention:"7 daily, 4 weekly, 3 monthly",workloads:["db"]}}, photos] }))
    .on(BackupService.method.listBackupFiles, ({ path }) => {
      const files = { "": filesOfBackup.top, "notes-db": filesOfBackup.volume }[path];
      return files ? { files } : new Refusal("failed_precondition", `the backup has no "${path}"`);
    })
    .on(BackupService.method.listBackupTargets, () => ({ targets: empty ? [] : [usb] }))
    .on(IdentityService.method.whoAmI, () => ({ device: { id: "d-laptop", name: "laptop", grants: [{ role: Role.ADMIN }] }, authorityId: "1f0c", controllerVersion: "0.1.0" }))
    .on(IdentityService.method.list, () => ({
      devices: [
        { id: "d-laptop", name: "laptop", approved: true, fingerprint, createdAt: ago(9_000 * minute), grants: [{ role: Role.ADMIN }] },
        ...(empty ? [] : [{ id: "d-phone", name: "phone", approved: !blocked, fingerprint, createdAt: ago(90 * minute), grants: [{ role: Role.VIEWER, stack: "notes" }] }]),
      ],
    }))
    .on(AccessService.method.getShellsAllowed, () => ({ allowed: condition === "fresh" }))
    .on(SecretService.method.list, () => ({ secrets: empty ? [] : [{ name: "notes-db-password", version: 2n, updatedAt: ago(9_000 * minute) }] }));
}

const crashLogs = `18:01:52 notes 1.4 starts
18:01:52 read configuration from /etc/notes/config.yaml
18:01:53 connect to db:5432
18:01:58 error: password authentication failed for user "notes"
18:01:58 exit with code 1
`;

const builtImage = (start: string) => `firekeeper.internal/w-shop@sha256:${start.padEnd(64, "0")}`;

/** One hour of samples with a time asleep in the middle. */
function seriesOf(metric: string, workloadId: string) {
  const count = 120;
  const sizes: Record<string, number> = { "memory.total": 32 * 2 ** 30, "disk.free": 0.9 * 2 ** 40, "disk.total": 2 * 2 ** 40 };
  if (metric in sizes) return { metric: metric.startsWith("disk") ? `${metric}:/srv` : metric, unit: "bytes", points: [{ time: ago(minute), value: sizes[metric] }], workloadId };
  const unit = metric.startsWith("cpu") ? "percent" : metric === "memory.used" ? "bytes" : "bytes/s";
  const scale = unit === "percent" ? 30 : unit === "bytes" ? 9 * 2 ** 30 : 3 * 2 ** 20;
  const points = Array.from({ length: count }, (_, index) => {
    const time = ago((count - index) * minute * 0.5);
    if (index > 50 && index < 75) return { time, gapReason: "ASLEEP" };
    if (index === 75) return { time, gapReason: metric === "memory.used" ? "OFFLINE" : "NEW_BASELINE" };
    return { time, value: scale * (0.5 + 0.3 * Math.sin(index / 9 + metric.length)) };
  });
  return { metric, unit, points, workloadId };
}
