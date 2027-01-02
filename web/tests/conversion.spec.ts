import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { expect, test, type Page } from "@playwright/test";

import { BackupService } from "../src/gen/firekeeper/v1/backup_pb";
import { Role } from "../src/gen/firekeeper/v1/common_pb";
import { IdentityService } from "../src/gen/firekeeper/v1/identity_pb";
import { ConversionState, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn, lost, Refusal } from "./controller";
import { expectUsable } from "./usable";

const stack = {
  name: "shop", revision: 3n, node: "storage",
  workloads: [{ id: "web", stack: "shop", name: "web", existing: true, image: "example/web:1.0" }],
};

const plan = {
  manifest: "name: shop\nbackup: { target: vault }", revision: 3n,
  backedUp: ["photos", "database"], backupTarget: "vault", backupSourceBytes: 7n << 30n,
  freezeLimit: durationFromMs(600_000), startTimeout: durationFromMs(1_800_000), uncheckedWorkloads: ["web"],
};

function ready() {
  return clusterIn("fresh")
    .on(StackService.method.get, () => ({ stack }))
    .on(BackupService.method.listBackupTargets, () => ({ targets: [{ name: "vault" }, { name: "archive" }] }))
    .on(StackService.method.planConversion, () => plan);
}

async function open(page: Page) {
  await page.goto("/stacks/shop");
  await page.getByRole("button", { name: "Convert containers" }).click();
  return page.getByRole("dialog");
}

test("conversion reviews the selected backup and invalidates a stale plan", async ({ page }) => {
  const controller = ready();
  await controller.attach(page);
  const dialog = await open(page);
  const confirm = dialog.getByRole("button", { name: "Convert", exact: true });
  for (const fact of ["photos, database to vault", "7.0 GiB allocated", "10 min", "30 min", "Test web after conversion"]) {
    await expect(dialog.getByText(fact)).toBeVisible();
  }
  await expectUsable(page);
  const wait = Promise.withResolvers<void>();
  await page.route("**/PlanConversion", async (route) => {
    await wait.promise;
    await route.fallback();
  });
  await dialog.getByLabel("Backup target").selectOption("archive");
  await expect(confirm).toBeDisabled();
  await expect(dialog.getByLabel("New manifest")).toHaveCount(0);
  controller.on(StackService.method.planConversion, () => ({ ...plan, backupTarget: "archive", backupSourceBytes: undefined, manifest: "name: shop\nbackup: { target: archive }" }));
  wait.resolve();
  await expect(dialog.getByText("photos, database to archive")).toBeVisible();
  await expect(dialog.getByText("Unknown", { exact: true })).toBeVisible();
  await expect(confirm).toBeEnabled();
  controller.on(StackService.method.get, () => ({ stack: { ...stack, revision: 4n } }));
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(dialog.getByText("The stack changed")).toBeVisible();
  await expect(confirm).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  controller.on(StackService.method.planConversion, () => plan);
  await page.getByRole("button", { name: "Convert containers" }).click();
  await expect(dialog.getByText("The stack changed")).toBeVisible();
  await expect(confirm).toBeDisabled();
  expect(controller.sent("PlanConversion").map((request) => request.backupTarget)).toEqual(["vault", "archive", "vault"]);
  expect(controller.sent("StartConversion")).toHaveLength(0);
});

test("an uncertain conversion stops and refreshes status", async ({ page }) => {
  let updates = 0;
  const controller = ready()
    .on(StackService.method.get, () => {
      updates++;
      return { stack };
    })
    .on(StackService.method.startConversion, () => lost);
  await controller.attach(page);
  const dialog = await open(page);
  const confirm = dialog.getByRole("button", { name: "Convert", exact: true });
  const before = updates;
  await confirm.click();
  await expect(dialog.getByText("Change not confirmed")).toBeVisible();
  await expect(dialog.getByText("Nothing changed")).toHaveCount(0);
  await expect(confirm).toBeDisabled();
  await expect.poll(() => updates).toBeGreaterThan(before);
  const sent = controller.sent("StartConversion");
  expect(sent.length).toBeGreaterThan(1);
  expect(new Set(sent.map((request) => request.change.requestId)).size).toBe(1);
  await expectUsable(page);
});

test("a stack grant alone cannot convert or undo", async ({ page }) => {
  const controller = ready();
  await controller.attach(page);
  await page.goto("/stacks/shop");
  await expect(page.getByRole("button", { name: "Convert containers" })).toBeVisible();
  controller.on(IdentityService.method.whoAmI, () => ({ device: { grants: [{ stack: "shop", role: Role.ADMIN }] } }));
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.getByRole("button", { name: "Convert containers" })).toHaveCount(0);
  controller.on(StackService.method.get, () => ({ stack: { ...stack, conversion: { state: ConversionState.SUCCEEDED, canUndo: true } } }));
  await page.reload();
  await expect(page.getByText("Conversion completed")).toBeVisible();
  await expect(page.getByRole("button", { name: "Undo conversion" })).toHaveCount(0);
  expect(controller.sent("PlanConversion")).toHaveLength(0);
});

test("conversion distinguishes absent backups from an unreadable plan", async ({ page }) => {
  const controller = ready()
    .on(BackupService.method.listBackupTargets, () => ({}))
    .on(StackService.method.planConversion, () => ({ revision: 3n, manifest: "name: shop" }));
  await controller.attach(page);
  const dialog = await open(page);
  await expect(dialog.getByText("No backup before conversion")).toBeVisible();
  await expect(dialog.getByText("Freeze limit")).toHaveCount(0);
  await dialog.getByRole("button", { name: "Cancel" }).click();
  controller.on(StackService.method.planConversion, () => new Refusal("permission_denied", "This device cannot read container settings.", 403));
  await page.getByRole("button", { name: "Convert containers" }).click();
  await expect(dialog.getByText(/cannot read container settings/)).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Convert", exact: true })).toBeDisabled();
});
