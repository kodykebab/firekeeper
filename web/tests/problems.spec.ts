import { expect, test } from "@playwright/test";

import { DeployService, DeployState } from "../src/gen/firekeeper/v1/deploy_pb";
import { IdentityService } from "../src/gen/firekeeper/v1/identity_pb";
import { Connectivity, Role, Summary, WorkloadKind } from "../src/gen/firekeeper/v1/common_pb";
import { NodeService } from "../src/gen/firekeeper/v1/node_pb";
import { WorkloadService } from "../src/gen/firekeeper/v1/workload_pb";
import { clusterIn, Refusal } from "./controller";

const allIsWell = "Nothing needs you";

for (const [name, connectivity, says] of [
  ["a node that is lost", Connectivity.UNREACHABLE, "1 thing needs you"],
  ["a node that stopped answering a moment ago", Connectivity.STALE, "No news yet from arch"],
  ["a node that the controller has not heard since its start", Connectivity.UNKNOWN, "No news yet from arch"],
  ["a host that sleeps", Connectivity.SLEEPING, allIsWell],
] as const) {
  test(`the overview is honest about ${name}`, async ({ page }) => {
    await clusterIn("fresh")
      .on(NodeService.method.list, () => ({ nodes: [{ id: "n-arch", name: "arch", approved: true, connectivity }] }))
      .attach(page);
    await page.goto("/");
    await expect(page.getByRole("heading", { level: 2 }).first()).toHaveText(says);
  });
}

test("the overview does not promise that all is well when the controller stops answering", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/");
  await expect(page.getByRole("heading", { name: allIsWell })).toBeVisible();
  controller.on(NodeService.method.list, () => new Refusal("unavailable", "the controller stops", 503));
  await expect(page.getByRole("heading", { name: "Nothing needed you at the last answer" })).toBeVisible({ timeout: 10_000 });
});

test("a problem leads to the logs, which are already open", async ({ page }) => {
  const controller = clusterIn("blocked").on(WorkloadService.method.retry, () => ({ jobIds: ["j-6"] }));
  await controller.attach(page);
  await page.goto("/");
  await page.getByRole("link", { name: "Read the logs: notes/web" }).click();
  await expect(page.getByLabel("Log output")).toContainText("password authentication failed");
  await page.getByRole("button", { name: "Retry" }).click();
  await expect.poll(() => controller.sent("Retry")).toMatchObject([{ targets: [{ workloadId: "w-web", expectedGeneration: 3n }] }]);
});

test("the logs of a healthy workload wait for the user", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByRole("tab", { name: "Summary" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByLabel("Log output")).toHaveCount(0);
  await page.getByRole("tab", { name: "Logs" }).click();
  await expect(page.getByLabel("Log output")).toBeVisible();
  await page.reload();
  await expect(page.getByLabel("Log output")).toBeVisible();
});

test("a repaired workload does not take the logs away", async ({ page }) => {
  const controller = clusterIn("blocked");
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  const logs = page.getByLabel("Log output");
  await expect(logs).toBeVisible();
  controller.on(WorkloadService.method.get, () => ({ workload: { id: "w-web", stack: "notes", name: "web", node: "arch", kind: WorkloadKind.CONTAINER, summary: Summary.RUNNING, fresh: true } }));
  await expect(page.getByText("The container ended 5 times")).toBeHidden({ timeout: 10_000 });
  await expect(logs).toBeVisible();
});

test("a role without the logs gets no error on a broken workload", async ({ page }) => {
  await clusterIn("blocked")
    .onStream(WorkloadService.method.streamLogs, () => new Refusal("permission_denied", "this needs the role operator", 403))
    .attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByText("The role of this device does not include the logs.")).toBeVisible();
  await expect(page.getByText("The logs ended")).toBeHidden();
});

test("a failed update is separate from runtime health and clears on success", async ({ page }) => {
  const failed = { id: "failed", workloadId: "w-shop", stack: "notes", workload: "shop", state: DeployState.FAILED };
  const controller = clusterIn("fresh").on(DeployService.method.list, () => ({ deploys: [failed] }));
  await controller.attach(page);
  await page.goto("/");
  await expect(page.getByText("Latest deployment failed")).toBeVisible();
  await expect(page.getByText(/App running\. Check/)).toBeVisible();
  await expect(page.getByRole("link", { name: "Review deployment: notes/shop" })).toHaveAttribute("href", "/workloads/w-shop?tab=deployments");
  controller.on(DeployService.method.list, () => new Refusal("unavailable", "no answer", 503));
  await expect(page.getByText("Check the app state and the build log before retrying.")).toBeVisible({ timeout: 10000 });
  controller.on(DeployService.method.list, () => ({ deploys: [{ ...failed, id: "next", state: DeployState.SUCCEEDED }, failed] }));
  await expect(page.getByRole("heading", { name: allIsWell })).toBeVisible({ timeout: 10000 });
});

test("the first step depends on access and node availability", async ({ page }) => {
  const controller = clusterIn("empty");
  await controller.attach(page);
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Invite node" })).toBeVisible();
  await expect(page.getByRole("link", { name: "New app" })).toHaveCount(0);
  controller.on(NodeService.method.list, () => ({ nodes: [{ id: "n", name: "first", approved: false }] }));
  await expect(page.getByRole("link", { name: "Review node" })).toHaveAttribute("href", "/nodes/first", { timeout: 10000 });
  controller.on(IdentityService.method.whoAmI, () => ({ device: { grants: [{ role: Role.VIEWER }, { role: Role.ADMIN, stack: "shop" }] } }));
  await page.goto("/nodes");
  await expect(page.getByText("first", { exact: true }).first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Invite node" })).toHaveCount(0);
  await page.goto("/new");
  await expect(page.getByText(/Ask a cluster admin/)).toBeVisible();
  await expect(page.getByLabel("Repository on GitHub")).toHaveCount(0);
});

test("search covers retained lines and scrolling up holds the reader's place", async ({ page }) => {
  const text = "discarded" + "one line\n".repeat(23000) + "unique result\n";
  await clusterIn("fresh").onStream(WorkloadService.method.streamLogs, () => [{ data: new TextEncoder().encode(text) }]).attach(page);
  await page.goto("/workloads/w-web?tab=logs");
  const log = page.getByLabel("Log output");
  await expect(page.getByText(/Earlier output/)).toBeVisible();
  await expect(log).not.toContainText("discarded");
  await log.evaluate((box) => { box.scrollTop = 0; });
  await page.getByRole("button", { name: "Jump to latest" }).click();
  await expect.poll(() => log.evaluate((box) => box.scrollTop)).toBeGreaterThan(0);
  await page.getByRole("searchbox", { name: "Search loaded lines" }).fill("UNIQUE");
  await expect(log).toHaveText("unique result");
  await expect(page.getByText("1 matching line", { exact: true })).toBeVisible();
});
