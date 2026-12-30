import { expect, test } from "@playwright/test";

import { Connectivity, Summary, WorkloadKind } from "../src/gen/firekeeper/v1/common_pb";
import { MetricsService, NodeService } from "../src/gen/firekeeper/v1/node_pb";
import { WorkloadService } from "../src/gen/firekeeper/v1/workload_pb";
import { clusterIn, Refusal } from "./controller";

const allIsWell = "Nothing needs you";

test("a fire is lit only when the page saw the workload broken and then running", async ({ page }) => {
  const controller = clusterIn("blocked");
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByText("Container died")).toBeVisible();
  const workload = { id: "w-web", stack: "notes", name: "web", node: "base", kind: WorkloadKind.CONTAINER };
  controller.on(WorkloadService.method.get, () => ({ workload: { ...workload, summary: Summary.UNKNOWN } }));
  await expect(page.getByText("Container died")).toBeHidden({ timeout: 10_000 });
  await expect(page.getByText("Bonfire lit")).toBeHidden();
  controller.on(WorkloadService.method.get, () => ({ workload: { ...workload, summary: Summary.RUNNING, fresh: true } }));
  await expect(page.getByText("Bonfire lit")).toBeVisible({ timeout: 10_000 });
  await page.reload();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("notes/web");
  await expect(page.getByText("Bonfire lit")).toBeHidden();
});

test("the overview adds up what the nodes use", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/");
  await expect(page.getByText(/^[\d.]+ GiB of 32.0 GiB$/)).toBeVisible();
  await expect(page.getByText("1.1 TiB of 2.0 TiB")).toBeVisible();
});

test("the overview works without the metrics", async ({ page }) => {
  await clusterIn("fresh")
    .on(MetricsService.method.query, () => new Refusal("permission_denied", "this needs the role viewer on the cluster", 403))
    .attach(page);
  await page.goto("/");
  await expect(page.getByRole("heading", { name: allIsWell })).toBeVisible();
  await expect(page.getByText("CPU")).toHaveCount(0);
});

test("the item under the focus shows its details", async ({ page, isMobile }) => {
  test.skip(isMobile, "a phone opens the workload instead");
  await clusterIn("blocked").attach(page);
  await page.goto("/stacks");
  await expect(page.getByRole("heading", { name: "notes/web" })).toBeVisible();
  await page.getByRole("link", { name: "db Running" }).focus();
  await expect(page.getByRole("heading", { name: "notes/db" })).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/workloads\/w-db/);
});

test("the keeper marks recovery only after the overview sees a problem clear", async ({ page }) => {
  const cluster = clusterIn("fresh");
  const node = { id: "n-base", name: "base", approved: true };
  cluster.on(NodeService.method.list, () => ({ nodes: [{ ...node, connectivity: Connectivity.UNREACHABLE }] }));
  await cluster.attach(page);
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "1 thing needs you" })).toBeVisible();
  await expect(page.getByText(/I can no longer sense/)).toBeVisible();
  cluster.on(NodeService.method.list, () => ({ nodes: [{ ...node, connectivity: Connectivity.ONLINE }] }));
  await expect(page.getByText(/The flame grows faint/)).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("heading", { name: "1 thing needs you" })).toBeVisible();
  cluster.on(NodeService.method.list, () => ({ nodes: [{ ...node, connectivity: Connectivity.ONLINE, ready: true }] }));
  await expect(page.getByText(/the embers stir once more/)).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("heading", { name: allIsWell })).toBeVisible();
  await page.reload();
  await expect(page.getByText(/Rest here awhile/)).toBeVisible();
});

test("shrine motion can be paused by keyboard and respects a change to reduced motion", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await clusterIn("fresh").attach(page);
  await page.goto("/");
  const shrine = page.locator(".shrine");
  const moving = () => shrine.evaluate((element) => element.getAnimations({ subtree: true }).some((animation) => animation.playState === "running"));
  await expect.poll(moving).toBe(true);
  await page.getByRole("button", { name: "Pause shrine motion" }).press("Enter");
  await expect.poll(moving).toBe(false);
  await page.getByRole("button", { name: "Resume shrine motion" }).press("Space");
  await expect.poll(moving).toBe(true);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await expect.poll(moving).toBe(false);
  await expect(page.getByRole("button", { name: "Pause shrine motion" })).toBeHidden();
  await expect(page.getByRole("heading", { name: allIsWell })).toBeVisible();
});
