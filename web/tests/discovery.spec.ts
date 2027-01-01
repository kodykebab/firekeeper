import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { expect, test } from "@playwright/test";

import { ObservedState, WorkloadKind } from "../src/gen/firekeeper/v1/common_pb";
import { DiscoveryService } from "../src/gen/firekeeper/v1/node_pb";
import { clusterIn, Refusal } from "./controller";
import { expectUsable } from "./usable";

const container = {
  node: "nas", kind: WorkloadKind.CONTAINER, name: "photos", composeProject: "album", composeService: "photos",
  state: ObservedState.RUNNING, fresh: true, age: durationFromMs(12_000), runtime: "/run/docker.sock",
  id: "photos", runtimeId: "abc", takeoverVersion: "single", projectVersion: "both", canAdminister: true,
};

test("project review stays within one runtime", async ({ page }) => {
  await clusterIn("fresh").on(DiscoveryService.method.list, () => ({
    workloads: [
      { ...container, dependsOn: ["db"] },
      { ...container, id: "db", runtimeId: "def", takeoverVersion: "database", name: "database", composeService: "db" },
      { ...container, id: "other", runtimeId: "ghi", runtime: "/run/podman.sock", projectVersion: "", takeoverVersion: "", projectProblem: "Another runtime", takeoverProblem: "Another runtime" },
    ],
  })).attach(page);
  await page.goto("/discovered");
  await expect(page.getByRole("link", { name: "Review project album" })).toHaveAttribute("href", "/apply?adopt=photos&adopt=db&review=both");
  await expect(page.getByRole("table")).toHaveCount(2);
});

test("read-only discovery still shows the container details", async ({ page }) => {
  const project = "archive".repeat(12);
  await clusterIn("fresh").on(DiscoveryService.method.list, () => ({
    workloads: [{ ...container, canAdminister: false, composeProject: project, name: project + "-photos-1", image: "photos@sha256:" + "a".repeat(64) }],
  })).attach(page);
  await page.goto("/discovered");
  await expect(page.getByText(/Read only/)).toBeVisible();
  await expect(page.getByRole("link", { name: /Manage|Review project/ })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Observe/ })).toHaveCount(0);
  await page.locator("table summary").press("Enter");
  await expect(page.getByText(/photos@sha256/)).toBeVisible();
  await expectUsable(page);
});

test("a failed refresh hides actions from the last successful inventory", async ({ page }) => {
  let offline = false;
  await clusterIn("fresh").on(DiscoveryService.method.list, () => offline
    ? new Refusal("unavailable", "The controller is offline.")
    : { workloads: [container] }).attach(page);
  await page.goto("/discovered");
  await expect(page.getByRole("link", { name: "Manage photos" })).toBeVisible();
  offline = true;
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.getByText(/The screen shows old data/)).toBeVisible();
  await expect(page.getByText("Unknown", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: /Manage|Review project/ })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Observe/ })).toHaveCount(0);
});
