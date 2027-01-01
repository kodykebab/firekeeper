import { expect, test } from "@playwright/test";

import { DiscoveryService } from "../src/gen/firekeeper/v1/node_pb";
import { PlannedChange, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn, lost, Refusal } from "./controller";
import { expectUsable } from "./usable";

const review = "/apply?adopt=one&adopt=two&review=selected";
const manifest = `apiVersion: firekeeper/v1
kind: Stack
name: notes
node: storage
workloads:
  db:
    container:
      existing: { id: ${"a".repeat(64)}, restart: always }
  web:
    container:
      existing: { id: ${"b".repeat(64)}, restart: always }
`;

function ready() {
  return clusterIn("fresh")
    .on(DiscoveryService.method.draftTakeover, () => ({ manifest }))
    .on(StackService.method.plan, ({ takeoverVersion }) => ({
      takeoverVersion,
      stacks: [{
        stack: "notes", node: "storage", revision: 7n,
        warnings: ["Firekeeper switches off the restart policy always of web"],
        workloads: ["db", "web"].map((name) => ({ name, change: PlannedChange.CREATE })),
      }],
    }));
}

test("a takeover carries the same inventory review through the draft, plan and save", async ({ page }) => {
  const controller = ready().on(StackService.method.apply, () => ({ jobIds: ["first", "second"] }));
  await controller.attach(page);
  const wait = Promise.withResolvers<void>();
  await page.route("**/DraftTakeover", async (route) => {
    await wait.promise;
    await route.fallback();
  });
  await page.goto(review);
  await expect(page.getByText("Checking the selected containers…")).toBeVisible();
  await expectUsable(page);
  wait.resolve();
  await expect(page.getByLabel("Manifest")).toBeVisible();
  await expectUsable(page);
  await page.getByLabel("Manifest").focus();
  await page.keyboard.press("Tab");
  await expect(page.getByRole("button", { name: "Show plan" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("table", { name: "Plan of notes" })).toBeVisible();
  await expectUsable(page);
  await page.getByRole("button", { name: "Apply this plan" }).click();
  await expect(page.getByRole("link", { name: "Follow the jobs" })).toHaveAttribute("href", "/activity");
  await expect(page.getByRole("main").getByRole("link", { name: "notes" })).toHaveAttribute("href", "/stacks/notes");
  await expect(page.getByRole("button", { name: "Show plan" })).toHaveCount(0);
  expect(controller.sent("DraftTakeover")).toMatchObject([{ ids: ["one", "two"], takeoverVersion: "selected" }]);
  expect(controller.sent("Plan")).toMatchObject([{ manifest, takeoverVersion: "selected" }]);
  expect(controller.sent("Apply")).toMatchObject([{ manifest, takeoverVersion: "selected", revisions: { notes: 7n }, nodes: { notes: "storage" } }]);
  await expectUsable(page);
});

test("an unconfirmed takeover requires a fresh review", async ({ page }) => {
  const controller = ready().on(StackService.method.apply, () => lost);
  await controller.attach(page);
  await page.goto(review);
  await page.getByRole("button", { name: "Show plan" }).click();
  await page.getByRole("button", { name: "Apply this plan" }).click();
  await expect(page.getByText("Takeover not confirmed")).toBeVisible();
  await expect(page.getByText("Nothing changed")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Show plan|Apply this plan/ })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Review inventory" })).toHaveAttribute("href", "/discovered");
  const ids = controller.sent("Apply").map((request) => request.change.requestId);
  expect(ids.length).toBeGreaterThan(1);
  expect(new Set(ids).size).toBe(1);
  await expectUsable(page);
});

test("a plan from an older controller invalidates the previous selection", async ({ page }) => {
  const controller = ready();
  await controller.attach(page);
  await page.goto(review);
  const plan = page.getByRole("button", { name: "Show plan" });
  await plan.click();
  const apply = page.getByRole("button", { name: "Apply this plan" });
  await expect(apply).toBeVisible();
  controller.on(StackService.method.plan, () => ({ stacks: [{ stack: "notes", node: "storage" }] }));
  await plan.click();
  await expect(page.getByText(/could not verify this selection/)).toBeVisible();
  await expect(apply).toHaveCount(0);
  await expectUsable(page);
});

test("only reviewed links can load a draft and a refusal leaves no controls", async ({ page }) => {
  const controller = ready().on(DiscoveryService.method.draftTakeover, () => new Refusal("permission_denied", "You need admin access to manage these containers.", 403));
  await controller.attach(page);
  await page.goto("/apply?adopt=one");
  await expect(page.getByText(/no inventory review/)).toBeVisible();
  expect(controller.sent("DraftTakeover")).toHaveLength(0);
  await expectUsable(page);
  await page.goto(review);
  await expect(page.getByText(/need admin access/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Show plan" })).toHaveCount(0);
  await expectUsable(page);
  controller.on(DiscoveryService.method.draftTakeover, () => ({ manifest: "" }));
  await page.goto(review);
  await expect(page.getByText(/No containers in this draft/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Show plan" })).toHaveCount(0);
  await expectUsable(page);
});
