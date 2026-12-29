import { expect, test } from "@playwright/test";

import { Connectivity } from "../src/gen/firekeeper/v1/common_pb";
import { NodeService } from "../src/gen/firekeeper/v1/node_pb";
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
