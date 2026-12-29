import { expect, test } from "@playwright/test";

import { Connectivity } from "../src/gen/firekeeper/v1/common_pb";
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
  await expect(page.getByLabel("Logs", { exact: true })).toContainText("password authentication failed");
  await page.getByRole("button", { name: "Retry" }).click();
  await expect.poll(() => controller.sent("Retry")).toMatchObject([{ targets: [{ workloadId: "w-web", expectedGeneration: 3n }] }]);
});

test("the logs of a healthy workload wait for the user", async ({ page }) => {
  const controller = clusterIn("fresh");
  await controller.attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByRole("button", { name: "Follow logs" })).toBeVisible();
  expect(controller.sent("StreamLogs")).toHaveLength(0);
});

test("a role without the logs gets no error on a broken workload", async ({ page }) => {
  await clusterIn("blocked")
    .onStream(WorkloadService.method.streamLogs, () => new Refusal("permission_denied", "this needs the role operator", 403))
    .attach(page);
  await page.goto("/workloads/w-web");
  await expect(page.getByText("The role of this device does not include the logs.")).toBeVisible();
  await expect(page.getByText("The logs ended")).toBeHidden();
});
