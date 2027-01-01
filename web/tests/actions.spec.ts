import { expect, type Page, test } from "@playwright/test";

import { CatalogService, UpdateState } from "../src/gen/firekeeper/v1/catalog_pb";
import { BackupService } from "../src/gen/firekeeper/v1/backup_pb";
import { ChannelService } from "../src/gen/firekeeper/v1/channel_pb";
import { Connectivity } from "../src/gen/firekeeper/v1/common_pb";
import { DiscoveryService, MemorySuggestions, MetricsService, NodeService } from "../src/gen/firekeeper/v1/node_pb";
import { ConversionState, PlannedChange, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { EventService, WorkloadService } from "../src/gen/firekeeper/v1/workload_pb";
import { AccessService, IdentityService, SecretService } from "../src/gen/firekeeper/v1/identity_pb";
import { clusterIn, lost, Refusal } from "./controller";
import { expectUsable } from "./usable";


test("recovery plan only extracts on the reviewed destination",async({page})=>{
 const controller=clusterIn("fresh").on(NodeService.method.list,()=>({nodes:[{id:"n-new",name:"new",approved:true,ready:true,connectivity:Connectivity.ONLINE}]})).on(BackupService.method.extractBackup,()=>({requestId:"new"}))
 await controller.attach(page)
 await page.goto("/recovery")
 const file=page.waitForEvent("download")
 await page.getByRole("button",{name:"Download recovery guide"}).click()
 expect((await file).suggestedFilename()).toBe("firekeeper-recovery.txt")
 await page.getByLabel("Host to review").selectOption("arch")
 await page.getByRole("link",{name:"Choose a point for new"}).first().click()
 await page.getByRole("button",{name:"Extract copy"}).first().click()
 const dialog=page.getByRole("dialog")
 await expect(dialog.getByText("Back into the volumes of the stack")).toHaveCount(0)
 await expect(dialog.getByLabel("Node",{exact:true})).toHaveValue("new")
 await dialog.getByLabel("Directory",{exact:true}).fill("/srv/restored/notes")
 await dialog.getByRole("button",{name:"Extract copy"}).click()
 await expect(dialog).toHaveCount(0)
 expect(controller.sent("ExtractBackup")[0]).toMatchObject({node:"new",stack:"notes",backupId:"backup-3",directory:"/srv/restored/notes"})
 expect(controller.sent("RestoreBackup")).toHaveLength(0)
})

test("notification markers survive navigation and are scoped to the displayed events", async({page})=>{
const time={seconds:1790000000n,nanos:0}
await clusterIn("fresh").on(EventService.method.list,()=>({events:[{id:3n,time,severity:"ERROR",kind:"backup.failed",message:"Backup failed",stack:"notes"},{id:2n,time,severity:"INFO",message:"Started",node:"arch"}]})).attach(page)
await page.goto("/stacks")
await page.getByRole("link",{name:"Unfinished jobs 1"}).click()
await expect(page.getByRole("combobox",{name:"Jobs",exact:true})).toHaveValue("unfinished")
await page.getByRole("link",{name:"Notifications 2 unread"}).click()
await page.getByLabel("Severity").selectOption("ERROR")
await page.getByRole("button",{name:"Mark visible as read"}).click()
await expect(page.getByRole("link",{name:"Notifications 1 unread"})).toBeVisible()
await page.reload()
await expect(page.getByRole("button",{name:"Mark unread"})).toBeVisible()
await page.getByText("Unread only").click()
await expect(page.getByText("Backup failed")).toHaveCount(0)
await expect(page.getByText("Started",{exact:true})).toBeVisible()
await expectUsable(page)
})

/** Presses Tab until the element has the focus, as a keyboard user does. */
async function tabTo(page: Page, name: string, key = "Tab") {
  for (let presses = 0; presses < 80; presses++) {
    await page.keyboard.press(key);
    const focused = await page.evaluate(() => document.activeElement?.getAttribute("aria-label") || document.activeElement?.textContent);
    if (focused?.trim() === name) return;
  }
  throw new Error(`the keyboard cannot reach ${name}`);
}

test("a restart needs only the keyboard, and the focus comes back", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByRole("heading", { name: "notes/web" })).toBeFocused();
  await tabTo(page, "Restart");
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("heading", { name: "Restart notes/web?" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("button", { name: "Restart" })).toBeFocused();
  expect(controller.sent("Restart")).toHaveLength(0);

  await page.keyboard.press("Enter");
  await expect(dialog).toBeVisible();
  await expect.poll(() => page.evaluate(() => !!document.activeElement?.closest("[role=dialog]"))).toBe(true);
  await tabTo(page, "Restart");
  await page.keyboard.press("Enter");
  await expect(dialog).toBeHidden();
  const [request] = controller.sent("Restart");
  expect(request.targets).toMatchObject([{ workloadId: "w-web", expectedGeneration: 3n }]);
});

test("a sleeping workload can stay awake for two hours", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/workloads/w-reports");
  await page.getByRole("button", { name: "Keep awake for 2 hours" }).click();
  await expect.poll(() => controller.sent("KeepAwake")).toMatchObject([{ workloadId: "w-reports", duration: { seconds: 7200n } }]);
  await page.getByRole("tab", { name: "Configuration" }).click();
  await expect(page.getByText("10 min without use")).toBeVisible();
});

test("a rollback names the version that the user chose", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await page.getByRole("button", { name: "Roll back" }).click();
  await expect(page.getByRole("heading", { name: "Roll notes/shop back to 51ab7e90c2d4?" })).toBeVisible();
  await expect(page.getByRole("dialog").getByText("run together during the switch")).toBeVisible();
  await page.getByRole("dialog").getByRole("button", { name: "Roll back" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  const [request] = controller.sent("Rollback");
  expect(request.target).toMatchObject({ workloadId: "w-shop", expectedGeneration: 3n });
  expect(request.image).toContain("@sha256:51ab7e90c2d4");
});

test("the limits of a build go back to the default with an empty field", async ({ page }) => {
  const controller = clusterIn("fresh").on(NodeService.method.setBuildLimits, () => ({}));
  await controller.attach(page);
  await page.goto("/nodes/arch");
  await page.getByRole("button", { name: "Build limits" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("Longest build in minutes")).toHaveValue("90");
  await expect(dialog.getByLabel("Memory of a build in MiB")).toHaveValue("");
  await expectUsable(page);
  await dialog.getByLabel("Memory of a build in MiB").fill("4 GiB");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog.getByText("Enter whole MiB")).toBeVisible();
  expect(controller.sent("SetBuildLimits")).toHaveLength(0);
  await dialog.getByLabel("Longest build in minutes").fill("");
  await dialog.getByLabel("Memory of a build in MiB").fill("4096");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("SetBuildLimits")).toMatchObject([{ id: "n-arch", time: { seconds: 0n }, memoryBytes: 4096n << 20n }]);
});

test("a workload with a ready image shows no deployments", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByRole("heading", { name: "Events" })).toBeVisible();
  await expect(page.getByRole("tab", { name: "Deployments" })).toBeHidden();
});

test("a change without a reply is repeated under the same request ID", async ({ page }) => {
  const controller = clusterIn("fresh");
  let calls = 0;
  controller.on(WorkloadService.method.restart, () => (++calls === 1 ? lost : { jobIds: ["j-4"] }));
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  await page.getByRole("button", { name: "Restart" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Restart" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  const ids = controller.sent("Restart").map((request) => request.change.requestId);
  expect(ids).toHaveLength(2);
  expect(ids[0]).toBe(ids[1]);
});

test("a refused change says why and is not repeated", async ({ page }) => {
  const controller = clusterIn("fresh").on(WorkloadService.method.restart, () => new Refusal("aborted", "somebody else changed this workload", 409));
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  await page.getByRole("button", { name: "Restart" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Restart" }).click();
  await expect(page.getByRole("dialog").getByText("somebody else changed this workload")).toBeVisible();
  expect(controller.sent("Restart")).toHaveLength(1);
});

test("only the plan that the user saw is applied", async ({ page }) => {
  const controller = clusterIn("stale");
  await controller.attach(page);
  await page.goto("/apply?stack=notes");
  const editor = page.getByRole("textbox", { name: "Manifest" });
  await expect(editor).toContainText("name: notes");
  await page.getByRole("button", { name: "Show plan" }).click();
  const apply = page.getByRole("button", { name: "Apply this plan" });
  await expect(apply).toBeVisible();
  await editor.click();
  await page.keyboard.type("# ");
  await expect(apply).toBeHidden();
  await expect(page.getByText("Show the plan again")).toBeVisible();
  await page.getByRole("button", { name: "Show plan" }).click();
  await apply.click();
  await expect(page.getByText("arch is offline")).toBeVisible();
  const [request] = controller.sent("Apply");
  expect(request.revisions).toEqual({ notes: 3n });
  expect(request.manifest).toBe(controller.sent("Plan")[1].manifest);
});

test("recovery needs a choice for each difference", async ({ page }) => {
  const controller = clusterIn("blocked");
  await controller.attach(page);
  await page.goto("/nodes/arch");
  const keep = page.getByRole("button", { name: "Keep these versions" });
  await expect(keep).toBeDisabled();
  await page.getByText("Node: generation 5").click();
  await keep.click();
  await page.getByRole("dialog").getByRole("button", { name: "Keep them" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  const choice = controller.sent("Recover").find((request) => request.change);
  expect(choice.winners).toEqual({ "w-web": 1 });
});

test("a node on another machine needs a new approval", async ({ page }) => {
  const controller = clusterIn("blocked").on(NodeService.method.approve, () => ({}));
  await controller.attach(page);
  await page.goto("/nodes/arch");
  await expect(page.getByText("on the Tailscale machine arch-2.example.ts.net")).toBeVisible();
  await page.getByRole("button", { name: "Approve" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "They are the same" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  expect(controller.sent("Approve")[0].id).toBe("n-arch");
});

test("a host sleeps only after a wake test that passed", async ({ page }) => {
  const controller = clusterIn("blocked").on(NodeService.method.testWake, () => ({}));
  await controller.attach(page);
  await page.goto("/nodes/arch");
  await expect(page.getByText("no packet woke the host")).toBeVisible();
  await expect(page.getByRole("button", { name: "Host sleep" })).toHaveCount(0);
  await page.getByRole("button", { name: "Test wake" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("somebody must switch it on")).toBeVisible();
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Suspend and wake" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("TestWake")[0].id).toBe("n-arch");
});

test("the time before a host sleeps can change", async ({ page }) => {
  const controller = clusterIn("fresh").on(NodeService.method.setHostSleep, () => ({}));
  await controller.attach(page);
  await page.goto("/nodes/arch");
  await expect(page.getByText("ada is logged in")).toBeVisible();
  const change = async (minutes: string, names: string) => {
    await page.getByRole("button", { name: "Host sleep" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Minutes without use").fill(minutes);
    await dialog.getByLabel("Other containers and VMs that may run").fill(names);
    await expectUsable(page);
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toBeHidden();
  };
  await change("45", "pihole, shop-db-1");
  await change("", "");
  const [later, never] = controller.sent("SetHostSleep");
  expect(later).toMatchObject({ id: "n-arch", ignored: ["pihole", "shop-db-1"] });
  expect(later.after.seconds).toBe(2_700n);
  expect(never.after).toBeUndefined();
});

test("a sleeping host can wake", async ({ page }) => {
  const controller = clusterIn("fresh").on(NodeService.method.wakeHost, () => ({}));
  const sleeping = { id: "n-attic", name: "attic", approved: true, connectivity: Connectivity.SLEEPING, announcedSleepAt: { seconds: 1_790_000_000n, nanos: 0 }, sleep: {} };
  controller.on(NodeService.method.get, () => ({ node: sleeping }));
  await controller.attach(page);
  await page.goto("/nodes/attic");
  await expect(page.getByText("Sleeping", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Wake host" }).click();
  await expect.poll(() => controller.sent("WakeHost").length).toBe(1);
  await expectUsable(page);
});

test("the removal of a lost node names its stacks", async ({ page }) => {
  const controller = clusterIn("fresh").on(NodeService.method.remove, () => ({}));
  await controller.attach(page);
  await page.goto("/nodes/arch");
  await page.getByRole("button", { name: "Remove node" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("If the host starts again")).toBeVisible();
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Remove" }).click();
  await expect(dialog).toBeHidden();
  const [request] = controller.sent("Remove");
  expect(request).toMatchObject({ id: "n-arch" });
  expect(request.stacks).toBeGreaterThan(0);
});

test("a new channel sends its URL and forgets it", async ({ page }) => {
  const controller = clusterIn("empty").on(ChannelService.method.setChannel, () => ({}));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Add channel" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name").fill("phone");
  await dialog.getByLabel("URL").fill("https://ntfy.example.com/topic ");
  await dialog.getByText("Errors only", { exact: true }).click();
  await dialog.getByText("Deployments", { exact: true }).click();
  await dialog.getByLabel("Stacks (optional)").fill("shop, notes");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Send and save" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("SetChannel")).toMatchObject([{ name: "phone", kind: 1, url: "https://ntfy.example.com/topic", filter: { errorsOnly: true, categories: ["deployments"], stacks: ["shop", "notes"] } }]);
  await page.getByRole("button", { name: "Add channel" }).click();
  await expect(dialog.getByLabel("URL")).toHaveValue("");
});

test("a filter can change without a channel secret", async ({ page }) => {
  const controller = clusterIn("fresh").on(ChannelService.method.filterChannel, () => ({}));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Filter", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("URL")).toHaveCount(0);
  await dialog.getByText("Backups", { exact: true }).click();
  await dialog.getByLabel("Stacks (optional)").fill("notes");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Save filter" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("FilterChannel")).toMatchObject([{ name: "phone", filter: { categories: ["backups"], stacks: ["notes"] } }]);
  expect(controller.sent("SetChannel")).toHaveLength(0);
});

test("a task runs now", async ({ page }) => {
  const controller = clusterIn("fresh").on(WorkloadService.method.run, () => ({ jobIds: ["j-run"] }));
  await controller.attach(page);
  await page.goto("/workloads/w-cleanup");
  await expect(page.getByRole("button", { name: "Restart" })).toBeHidden();
  await page.getByRole("button", { name: "Run now" }).click();
  await expect.poll(() => controller.sent("Run")).toMatchObject([{ target: { workloadId: "w-cleanup", expectedGeneration: 3n } }]);
});

test("an older controller cannot silently ignore a filter", async ({ page }) => {
  const controller = clusterIn("empty").on(ChannelService.method.listChannels, () => ({}));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Add channel" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText(/Upgrade the controller to filter messages/)).toBeVisible();
  await expect(dialog.getByLabel("Stacks (optional)")).toHaveCount(0);
});

test("a channel for email sends only the fields of email", async ({ page }) => {
  const controller = clusterIn("empty").on(ChannelService.method.setChannel, () => ({}));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Add channel" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Kind").selectOption("Telegram");
  await dialog.getByLabel("ID of the chat").fill("42");
  await dialog.getByLabel("Kind").selectOption("Email");
  await dialog.getByLabel("Name").fill("mail");
  await dialog.getByLabel("Mail server").fill("smtps://smtp.example.com");
  await dialog.getByLabel("From").fill("home@example.com");
  await dialog.getByLabel("To", { exact: true }).fill("me@example.com");
  await expectUsable(page);
  await dialog.getByLabel("Kind").selectOption("Discord");
  await dialog.getByLabel("URL of the webhook").fill("https://discord.com/api/webhooks/1/key");
  await dialog.getByRole("button", { name: "Send and save" }).click();
  await expect(dialog).toBeHidden();
  const [sent] = controller.sent("SetChannel");
  expect(sent).toMatchObject({ name: "mail", kind: 4, url: "https://discord.com/api/webhooks/1/key" });
  expect(sent).toMatchObject({ recipient: "", sender: "" });
});

test("old data says that it is old", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.clock.install();
  await page.goto("/stacks");
  await expect(page.getByText(/^Updated /)).toBeVisible();
  controller.on(StackService.method.list, () => new Refusal("unavailable", "the controller is not reachable", 503));
  await page.clock.runFor(20_000);
  await expect(page.getByText(/^Old data, from \d+ s ago$/)).toBeVisible();
  await expect(page.getByText("The screen shows old data")).toBeVisible();
  await expect(page.getByRole("link", { name: "notes" })).toBeVisible();
});

test("an ended session says what to do", async ({ page }) => {
  await clusterIn("fresh").on(NodeService.method.list, () => new Refusal("unauthenticated", "the session ended", 401)).attach(page);
  await page.goto("/nodes");
  await expect(page.getByRole("alert")).toContainText("Run fk ui again");
});

test("a limited role hides only what it cannot see", async ({ page }) => {
  const no = () => new Refusal("permission_denied", "this needs the role admin", 403);
  await clusterIn("fresh").on(IdentityService.method.list, no).on(SecretService.method.list, no).on(EventService.method.list, no).attach(page);
  await page.goto("/settings");
  await expect(page.getByRole("heading", { name: "Versions" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Devices" })).toBeHidden();
  await page.goto("/workloads/w-web");
  await expect(page.getByText("does not include the events")).toBeVisible();
});

test("the settings show no group that the role cannot see", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/settings");
  const jumps = page.getByRole("navigation", { name: "Groups of settings" }).getByRole("link");
  await expect(jumps).toHaveText(["Access", "Connections", "Workloads", "Appearance", "Controller"]);
  const no = () => new Refusal("permission_denied", "this needs the role admin", 403);
  controller.on(SecretService.method.list, no).on(AccessService.method.getShellsAllowed, no).on(MetricsService.method.getMemorySuggestions, no);
  await page.reload();
  await expect(jumps).toHaveText(["Access", "Connections", "Appearance", "Controller"]);
  await expect(page.getByRole("heading", { level: 2 })).toHaveText(["Access", "Connections", "Appearance", "Controller"]);
});

test("the address of a group of settings leads to the group", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/settings");
  await page.getByRole("link", { name: "Workloads" }).click();
  await expect(page.getByRole("heading", { name: "Workloads" })).toBeInViewport();
  await page.goto("/nodes");
  await page.goto("/settings#workloads");
  await expect(page.getByRole("heading", { name: "Workloads" })).toBeInViewport();
});

test("a secret goes to the controller and never into the page", async ({ page }) => {
  const controller = clusterIn("fresh").on(SecretService.method.set, () => ({ version: 1n }));
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Add secret" }).click();
  await page.getByLabel("Name", { exact: true }).fill("smtp-password");
  await page.getByLabel("Value", { exact: true }).fill("correct horse");
  await page.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  expect(new TextDecoder().decode(controller.sent("Set")[0].value)).toBe("correct horse");
  expect(await page.content()).not.toContain("correct horse");
});

test("the idle screen looks back as far as the user chose", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/idle");
  await page.getByRole("tab", { name: "30 days" }).click();
  await expect(page.getByText("82% · 590.4 h")).toBeVisible();
});

test("a found workload can be observed", async ({ page }) => {
  const controller = clusterIn("blocked").on(DiscoveryService.method.observe, () => ({}));
  await controller.attach(page);
  await page.goto("/discovered");
  await page.getByRole("button", { name: "Observe immich-server" }).click();
  await expect.poll(() => controller.sent("Observe").map((request) => request.id)).toEqual(["arch/docker/immich-server"]);
});

test("a blocked project still allows deliberate individual management", async ({ page }) => {
  await clusterIn("blocked").attach(page);
  await page.goto("/discovered");
  await expect(page.getByText("Project unavailable")).toBeVisible();
  await expect(page.getByRole("link", { name: /Review project/ })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Manage backup" })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Manage immich-server" })).toHaveAttribute("href", "/apply?adopt=arch%2Fdocker%2Fimmich-server&review=server-only");
});

test("the containers of a project become one stack", async ({ page }) => {
  const manifest = "apiVersion: firekeeper/v1\nkind: Stack\nname: immich\nnode: arch\n";
  const controller = clusterIn("fresh")
    .on(DiscoveryService.method.draftTakeover, () => ({ manifest }))
    .on(StackService.method.plan, ({ takeoverVersion }) => ({ takeoverVersion, stacks: [{ stack: "immich", node: "arch", warnings: ["Firekeeper switches off the restart policy always of server"], workloads: [{ name: "server", change: PlannedChange.CREATE }] }] }));
  await controller.attach(page);
  await page.goto("/discovered");
  await expect(page.getByRole("link", { name: "Manage immich-server" })).toBeVisible();
  await expect(page.getByText("Depends on db")).toBeVisible();
  await page.getByRole("link", { name: "Review project immich" }).click();
  await expect(page.getByRole("heading", { name: "Manage existing containers" })).toBeVisible();
  await page.getByRole("button", { name: "Show plan" }).click();
  await expect(page.getByText("switches off the restart policy")).toBeVisible();
  await expect(page.getByRole("button", { name: "Apply this plan" })).toBeVisible();
  expect(controller.sent("DraftTakeover")[0]).toMatchObject({ ids: ["arch/docker/immich-server", "arch/docker/immich-db"], takeoverVersion: "whole-project" });
});

test("the chart gives its values to the keyboard", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/nodes/arch?tab=metrics");
  const chart = page.getByRole("figure").filter({ hasText: "Memory used" });
  await chart.getByText("Compare earlier and later samples").click();
  await expect(chart.getByText(/Earlier .*\(51\/60\).*Later .*\(44\/60\)/)).toBeVisible();
  await chart.getByRole("application").focus();
  await page.keyboard.press("ArrowLeft");
  await expect(chart.locator("[aria-live]")).toHaveText(/ \d+\.\d GiB$/);
  for (let presses = 0; presses < 55; presses++) await page.keyboard.press("ArrowLeft");
  await expect(chart.locator("[aria-live]")).toHaveText(/asleep$/);
});

test("shells turn on only after a question", async ({ page }) => {
  let allowed = false;
  const controller = clusterIn("empty")
    .on(AccessService.method.getShellsAllowed, () => ({ allowed }))
    .on(AccessService.method.allowShells, (request) => {
      allowed = request.allowed;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Turn shells on" }).click();
  await expect(page.getByText("also its secrets")).toBeVisible();
  await expectUsable(page);
  expect(controller.sent("AllowShells")).toHaveLength(0);
  await page.getByRole("button", { name: "Turn on", exact: true }).click();
  await expect(page.getByText("Shells are on.")).toBeVisible();
  await page.getByRole("button", { name: "Turn shells off" }).click();
  await page.getByRole("button", { name: "Turn off", exact: true }).click();
  await expect(page.getByText("Shells are off.")).toBeVisible();
  expect(controller.sent("AllowShells")).toMatchObject([{ allowed: true }, { allowed: false }]);
});

test("saving suggestions name their risk first", async ({ page }) => {
  let suggestions = MemorySuggestions.CAREFUL;
  const controller = clusterIn("empty")
    .on(MetricsService.method.getMemorySuggestions, () => ({ suggestions }))
    .on(MetricsService.method.setMemorySuggestions, (request) => {
      suggestions = request.suggestions;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Save more memory" }).click();
  await expect(page.getByText("the system can end an app")).toBeVisible();
  await expectUsable(page);
  expect(controller.sent("SetMemorySuggestions")).toHaveLength(0);
  await page.getByRole("dialog").getByRole("button", { name: "Save more memory" }).click();
  await expect(page.getByText("Saving. Suggestions count the average use")).toBeVisible();
  expect(controller.sent("SetMemorySuggestions")).toMatchObject([{ suggestions: MemorySuggestions.SAVING }]);
});

test("memory margin keeps the selected calculation", async ({page})=>{
 const controller=clusterIn("fresh")
 .on(MetricsService.method.getMemorySuggestions,()=>({suggestions:MemorySuggestions.CAREFUL,marginPercent:50}))
 .on(MetricsService.method.setMemorySuggestions,()=>({}))
 await controller.attach(page)
 await page.goto("/settings")
 await page.locator("#memory-margin").fill("75")
 await page.getByRole("button",{name:"Save margin"}).click()
 await expect.poll(()=>controller.sent("SetMemorySuggestions")).toMatchObject([{suggestions:MemorySuggestions.CAREFUL,marginPercent:75}])
})

test("a terminal takes the keys and shows how the shell ended", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  const typed: string[] = [];
  let end = () => {};
  await page.routeWebSocket("**/terminal/w-web", (socket) => {
    end = () => socket.send(JSON.stringify({ exitCode: 3 }));
    socket.onMessage((message) => {
      if (typeof message === "string") return expect(JSON.parse(message).columns).toBeGreaterThan(20);
      typed.push(message.toString());
      socket.send(Buffer.from(message.toString().replace("\r", "\r\n/app # ")));
    });
    socket.send(Buffer.from("/app # "));
  });
  await page.goto("/workloads/w-web");
  await page.getByRole("button", { name: "Open terminal" }).click();
  await expect(page.getByText("Shift+F6 leaves the terminal.")).toBeVisible();
  await page.keyboard.type("ls -l");
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await expect.poll(() => typed.join("")).toBe("ls -l\t\r");
  await expect(page.getByRole("group", { name: "Terminal" })).toContainText("/app # ls -l");
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}_terminal.png`, fullPage: true });
  await expectUsable(page);

  await page.keyboard.press("Shift+F6");
  await expect(page.getByRole("button", { name: "Close terminal" })).toBeFocused();
  end();
  await expect(page.getByText("Its exit code is 3.")).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("button", { name: "Open terminal" })).toBeVisible();
});

test("a terminal stays open while the user looks at the logs", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  const sizes: { columns: number }[] = [];
  let closed = false;
  await page.routeWebSocket("**/terminal/w-web", (socket) => {
    socket.onMessage((message) => typeof message === "string" && sizes.push(JSON.parse(message)));
    socket.onClose(() => (closed = true));
    socket.send(Buffer.from("/app # "));
  });
  await page.goto("/workloads/w-web");
  await page.getByRole("button", { name: "Open terminal" }).click();
  await expect(page.getByText("Shift+F6 leaves the terminal.")).toBeVisible();
  await page.getByRole("tab", { name: "Logs" }).click();
  await expect(page.getByLabel("Log output")).toBeVisible();
  await expect(page.getByRole("group", { name: "Terminal" })).toBeHidden();
  await page.getByRole("tab", { name: "Summary" }).click();
  await expect(page.getByRole("group", { name: "Terminal" })).toContainText("/app #");
  expect(closed).toBe(false);
  expect(Math.min(...sizes.map(({ columns }) => columns))).toBeGreaterThan(20);
});

test("a refused terminal says why", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.routeWebSocket("**/terminal/w-web", (socket) => socket.send(JSON.stringify({ exitCode: 0, error: "the shell is off in this cluster" })));
  await page.goto("/workloads/w-web");
  await page.getByRole("button", { name: "Open terminal" }).click();
  await expect(page.getByRole("alert")).toContainText("the shell is off in this cluster");
});

test("an installed app shows its password once", async ({ page }) => {
  const controller = clusterIn("fresh");
  const saved: string[] = [];
  let applied = "";
  controller
    .on(SecretService.method.set, ({ name, value }) => {
      saved.push(`${name}=${new TextDecoder().decode(value)}`);
      return { version: 1n };
    })
    .on(StackService.method.apply, ({ manifest }) => {
      applied = manifest;
      return { jobIds: ["j-3"] };
    });
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Install PostgreSQL" }).click();
  await page.getByLabel("Stack", { exact: true }).fill("shop");
  await expect(page.getByLabel("Address")).toHaveCount(0);
  await page.getByRole("dialog").getByRole("button", { name: "Install", exact: true }).click();
  await expect(page.getByText("shop-postgres-password")).toBeVisible();
  const [name, password] = saved[0].split("=");
  expect(name).toBe("shop-postgres-password");
  expect(password).toMatch(/^[a-z2-9]{26}$/);
  await expect(page.getByText(password)).toBeVisible();
  expect(applied).toBe("name: shop");
  await expectUsable(page);
  await page.getByRole("button", { name: "Done" }).click();
  await expect(page.getByText(password)).toHaveCount(0);
});

test("a refused app leaves no secret", async ({ page }) => {
  const controller = clusterIn("fresh");
  const removed: string[] = [];
  controller
    .on(SecretService.method.set, () => ({ version: 1n }))
    .on(SecretService.method.remove, ({ name }) => {
      removed.push(name);
      return {};
    })
    .on(StackService.method.plan, () => new Refusal("invalid_argument", "the node arch cannot create the volume"));
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Install PostgreSQL" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Install", exact: true }).click();
  await expect(page.getByText("cannot create the volume")).toBeVisible();
  expect(removed).toEqual(["postgres-postgres-password"]);
});

test("an app of another catalog asks before it reads a secret", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(CatalogService.method.draft, ({ stack }) => ({ manifest: `name: ${stack}`, existingSecrets: stack === "wiki" ? ["wiki-key"] : [] }))
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "pages", node: "arch" }] }))
    .on(StackService.method.apply, () => ({}));
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Install Wiki" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Install it only if you trust the author")).toBeVisible();
  await dialog.getByRole("button", { name: "Install", exact: true }).click();
  await expect(dialog.getByText("wiki-key. Install again to agree")).toBeVisible();
  await expectUsable(page);
  expect(controller.sent("Apply")).toHaveLength(0);
  await dialog.getByLabel("Stack", { exact: true }).fill("pages");
  await dialog.getByRole("button", { name: "Install", exact: true }).click();
  await expect(dialog.getByText("Show the stack pages")).toBeVisible();
  await expect(dialog.getByRole("heading", { name: "Wiki starts on arch" })).toBeVisible();
  expect(controller.sent("Apply")[0]).toMatchObject({ nodes: { pages: "arch" } });
});

const wikiRights = ["wiki connects to your local network: the node, your other devices and other stacks", "wiki opens port 8080/tcp of the node for your local network"];

test("an app of another catalog gets more access only after a yes to each right", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(CatalogService.method.list, () => ({ apps: [{ name: "friends/wiki", catalog: "friends", title: "Wiki", version: "1.2.0", rights: wikiRights }] }))
    .on(CatalogService.method.draft, ({ stack }) => ({ manifest: `name: ${stack}`, rights: wikiRights }))
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "wiki", node: "arch" }] }))
    .on(StackService.method.apply, () => ({}));
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Install Wiki" }).click();
  const dialog = page.getByRole("dialog");
  const install = dialog.getByRole("button", { name: "Install", exact: true });
  await expect(dialog.getByText("not your local network")).toHaveCount(0);
  await dialog.getByText(wikiRights[0]).click();
  await expect(install).toBeDisabled();
  await dialog.getByText(wikiRights[1]).click();
  await expectUsable(page);
  await install.click();
  await expect(dialog.getByRole("heading", { name: "Wiki starts on arch" })).toBeVisible();
});

test("an update asks again before the app gets a new right", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(CatalogService.method.listUpdates, () => ({ updates: [{ stack: "wiki", app: "friends/wiki", title: "Wiki", from: "1.1.0", to: "1.2.0", state: UpdateState.AVAILABLE, newRights: wikiRights.slice(1) }] }))
    .on(CatalogService.method.startUpdate, () => ({}));
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Update" }).click();
  const dialog = page.getByRole("dialog");
  const update = dialog.getByRole("button", { name: "Update", exact: true });
  await expect(update).toBeDisabled();
  await dialog.getByText(wikiRights[1]).click();
  await expectUsable(page);
  await update.click();
  await expect.poll(() => controller.sent("StartUpdate")).toMatchObject([{ to: "1.2.0", agreedRights: wikiRights.slice(1) }]);
});

test("a catalog of somebody else", async ({ page }) => {
  const controller = clusterIn("fresh").on(CatalogService.method.setCatalog, () => ({})).on(CatalogService.method.removeCatalog, () => ({}));
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Download now" }).click();
  await expect.poll(() => controller.sent("SetCatalog")).toMatchObject([{ name: "friends", url: "https://example.com/apps.tar.gz" }]);
  await page.getByRole("button", { name: "Add catalog" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name").fill("club");
  await dialog.getByLabel("URL").fill("https://example.com/club.tar.gz");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(controller.sent("SetCatalog")[1]).toMatchObject({ name: "club", url: "https://example.com/club.tar.gz" });
  await page.getByRole("button", { name: "Remove" }).click();
  await dialog.getByRole("button", { name: "Remove", exact: true }).click();
  await expect.poll(() => controller.sent("RemoveCatalog")).toMatchObject([{ name: "friends" }]);
});

test("an update says what happens to the data and what changed", async ({ page }) => {
  const controller = clusterIn("fresh");
  let started = "";
  controller.on(CatalogService.method.startUpdate, ({ stack, app, to, withoutBackup }) => {
    started = `${stack} ${app} ${to} ${withoutBackup}`;
    return {};
  });
  await controller.attach(page);
  await page.goto("/apps");
  await page.getByRole("button", { name: "Update" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("the old version and its data come back")).toBeVisible();
  await expect(dialog.getByRole("link", { name: "Read what changed" })).toHaveAttribute("href", "https://usememos.com");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Update", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(started).toBe("notes memos 26.11.3 false");
});

test("a move shows the new places before it starts", async ({ page }) => {
  const controller = clusterIn("fresh");
  let started = "";
  controller
    .on(NodeService.method.list, () => ({ nodes: ["arch", "attic"].map((name) => ({ id: `n-${name}`, name, approved: true, connectivity: Connectivity.ONLINE })) }))
    .on(StackService.method.startMove, ({ stack, node, revision }) => {
      started = `${stack} ${node} ${revision}`;
      return {};
    });
  await controller.attach(page);
  await page.goto("/stacks/notes");
  await page.getByRole("button", { name: "Move stack", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("New node")).toHaveValue("attic");
  await expect(dialog.getByText("/var/lib/firekeeper-volumes/notes/notes-db")).toBeVisible();
  await expect(dialog.getByText("the port 9000 of web")).toBeVisible();
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Move", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(started).toBe("notes attic 3");
});

test("a conversion shows its plan first, and can go back", async ({ page }) => {
  const controller = clusterIn("fresh");
  const calls: string[] = [];
  const problems = ["db: it is privileged"];
  const stack = {
    name: "shop", node: "arch", revision: 3n, workloads: [{ id: "w-db", stack: "shop", name: "db", node: "arch", existing: true }],
    conversion: undefined as { state: ConversionState; oldContainers?: string[]; canUndo?: boolean; error?: string } | undefined,
  };
  controller
    .on(StackService.method.get, () => ({ stack }))
    .on(BackupService.method.listBackupTargets, () => ({ targets: [{ name: "usb" }, { name: "nas" }] }))
    .on(StackService.method.planConversion, ({ backupTarget }) => {
      calls.push(`plan ${backupTarget}`);
      if (backupTarget === "usb") return { problems };
      return { manifest: "name: shop\n", revision: 3n, notes: ["db: it had no memory limit, and gets 512 MiB now"], newSecrets: ["shop-db-password"], backedUp: ["data"] };
    })
    .on(StackService.method.startConversion, ({ stack: name, manifest, revision }) => {
      calls.push(`start ${name} ${manifest.trim()} ${revision}`);
      stack.conversion = { state: ConversionState.BACKING_UP };
      return {};
    })
    .on(StackService.method.undoConversion, ({ stack: name }) => {
      calls.push(`undo ${name}`);
      stack.conversion = { state: ConversionState.FAILED, error: "db: CRASH_LOOP. The old containers run again" };
      return {};
    });
  await controller.attach(page);
  await page.goto("/stacks/shop");
  await page.getByRole("button", { name: "Convert containers" }).click();
  const dialog = page.getByRole("dialog");
  const convert = dialog.getByRole("button", { name: "Convert", exact: true });
  await expect(dialog.getByText("it is privileged")).toBeVisible();
  await expect(convert).toBeDisabled();
  await dialog.getByLabel("Backup target").selectOption("nas");
  await expect(dialog.getByText("gets 512 MiB now")).toBeVisible();
  await expect(dialog.getByText("shop-db-password")).toBeVisible();
  await expect(dialog.getByLabel("New manifest")).toHaveText(/name: shop/);
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/convert.png` });
  await convert.click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("The old containers still run.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Convert containers" })).toHaveCount(0);

  stack.conversion = { state: ConversionState.SUCCEEDED, oldContainers: ["shop-db-1"], canUndo: true };
  await page.reload();
  await expect(page.getByText("shop-db-1 (stopped)")).toBeVisible();
  await page.getByRole("button", { name: "Undo conversion" }).click();
  await dialog.getByRole("button", { name: "Go back" }).click();
  await expect(page.getByText("The old containers run again")).toBeVisible();
  await expectUsable(page);
  expect(calls).toEqual(["plan usb", "plan nas", "start shop name: shop 3", "undo shop"]);
});

test("a compose file becomes a manifest to check", async ({ page }) => {
  const controller = clusterIn("fresh");
  const saved: string[] = [];
  controller
    .on(StackService.method.draftImport, ({ node, variables }) => ({
      manifest: `name: shop\nnode: ${node}\n`, notes: ["db: left out labels", `read ${variables}`], secrets: { "shop-db-password": "hunter2" },
    }))
    .on(SecretService.method.set, ({ name, value }) => {
      saved.push(`${name}=${new TextDecoder().decode(value)}`);
      return { version: 1n };
    });
  await controller.attach(page);
  await page.goto("/apply");
  await page.getByRole("button", { name: "Import a compose file" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: "Compose file" }).fill("services: {}");
  await dialog.getByLabel("Content of .env").fill("A=b");
  await dialog.getByLabel("Node").selectOption("arch");
  await expectUsable(page, "[role=dialog]");
  await dialog.getByRole("button", { name: "Import", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByLabel("Manifest")).toContainText("node: arch");
  await expect(page.getByText("db: left out labels")).toBeVisible();
  await expect(page.getByText("read A=b")).toBeVisible();
  await expectUsable(page);
  expect(saved).toEqual(["shop-db-password=hunter2"]);
});

test("the removal of a preview says that its data goes too", async ({ page }) => {
  const controller = clusterIn("fresh").on(StackService.method.get, () => ({ stack: { name: "shop-pr-12", node: "arch", previewOf: "shop", volumes: [{ name: "data", directory: "/var/lib/firekeeper-volumes/shop-pr-12/data", preview: true }] } }));
  await controller.attach(page);
  await page.goto("/stacks/shop-pr-12");
  await page.getByRole("button", { name: "Remove stack" }).click();
  await expect(page.getByRole("dialog").getByText("The volumes of this preview go too.")).toBeVisible();
});

test("switching appearance reloads settings only after a successful save", async ({ page }, info) => {
  await clusterIn("fresh").attach(page);
  const bonfire = info.project.name.startsWith("bonfire-");
  const switchTo = page.getByRole("button", { name: bonfire ? "Switch to Carbon" : "Switch to Bonfire" });
  let saved = "";
  let requests = 0;
  await page.route("**/appearance", (route) => {
    const request = route.request();
    expect(request.method()).toBe("POST");
    expect(request.headers().authorization).toBe("Bearer test");
    if (++requests === 1) return route.fulfill({ status: 500 });
    saved = request.postData()!;
    return route.fulfill({ status: 204 });
  });
  await page.route("**/settings*", (route) => saved
    ? route.fulfill({ path: saved === "bonfire" ? "dist/bonfire/index.html" : "dist/index.html", contentType: "text/html" })
    : route.fallback());
  await page.goto("/settings#appearance");
  await switchTo.click();
  await page.getByRole("button", { name: "Cancel" }).click();
  expect(requests).toBe(0);
  await switchTo.click();
  const confirm = page.getByRole("button", { name: "Switch and reload" });
  await confirm.click();
  await expect(page.getByRole("alert")).toContainText("Could not save");
  await confirm.click();
  await expect(page.getByRole("button", { name: bonfire ? "Switch to Bonfire" : "Switch to Carbon" })).toBeVisible();
  await expect(page).toHaveURL(/settings#appearance$/);
  expect(requests).toBe(2);
  expect(saved).toBe(bonfire ? "carbon" : "bonfire");
});
