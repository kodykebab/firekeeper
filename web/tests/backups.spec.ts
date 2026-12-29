import { readFile } from "node:fs/promises";

import { expect, test } from "@playwright/test";

import { BackupService } from "../src/gen/firekeeper/v1/backup_pb";
import { StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn, Refusal } from "./controller";
import { expectUsable } from "./usable";

test("a restore goes into the volumes or into a directory", async ({ page }) => {
  const controller = clusterIn("fresh").on(BackupService.method.restoreBackup, () => ({ requestId: "r-2" })).on(BackupService.method.extractBackup, () => ({ requestId: "r-3" }));
  await controller.attach(page);
  await page.goto("/backups/notes");
  await page.getByRole("button", { name: "Restore" }).nth(1).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("The present data stays in the volumes")).toBeVisible();
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Restore" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("RestoreBackup")).toMatchObject([{ stack: "notes", backupId: "backup-27" }]);

  await page.getByRole("button", { name: "Restore" }).first().click();
  await dialog.getByText("Into an empty directory").click();
  await dialog.getByRole("button", { name: "Restore" }).click();
  await expect(dialog.getByText("Enter the full path")).toBeVisible();
  await dialog.getByRole("textbox", { name: "Directory", exact: true }).fill("/srv/restored");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Restore" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("ExtractBackup")).toMatchObject([{ stack: "notes", backupId: "backup-3", node: "arch", directory: "/srv/restored" }]);
});

test("a backup by hand and the end of replaced data", async ({ page }) => {
  const controller = clusterIn("blocked").on(BackupService.method.startBackup, () => ({ requestId: "r-2" })).on(BackupService.method.discardReplaced, () => ({ requestId: "r-3" }));
  await controller.attach(page);
  await page.goto("/backups/notes");
  await page.getByRole("button", { name: "Back up now" }).click();
  await expect.poll(() => controller.sent("StartBackup")).toMatchObject([{ stack: "notes" }]);
  await page.getByRole("button", { name: "Delete replaced data" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await expect.poll(() => controller.sent("DiscardReplaced")).toMatchObject([{ stack: "notes" }]);
});

test("a check of the newest backup", async ({ page }) => {
  const controller = clusterIn("fresh").on(BackupService.method.checkBackup, () => ({ requestId: "r-2" }));
  await controller.attach(page);
  await page.goto("/backups/notes");
  await page.getByRole("button", { name: "Check the newest backup" }).click();
  await expect.poll(() => controller.sent("CheckBackup")).toMatchObject([{ stack: "notes" }]);
});

test("a stack without backups says what to do", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/backups/photos");
  await expect(page.getByText("Nothing copies the data in library")).toBeVisible();
  await expect(page.getByRole("button", { name: "Back up now" })).toBeHidden();
  await expectUsable(page);
});

test("a new target keeps no key in the page", async ({ page }) => {
  const controller = clusterIn("fresh").on(BackupService.method.setBackupTarget, () => ({}));
  await controller.attach(page);
  await page.goto("/backups");
  await page.getByRole("button", { name: "Add target" }).click();
  const dialog = page.getByRole("dialog");
  await expectUsable(page);
  await dialog.getByLabel("Name").fill("cloud");
  await dialog.getByLabel("Kind").selectOption("sftp");
  await expect(dialog.getByLabel("Private key")).toBeVisible();
  await expectUsable(page);
  await dialog.getByLabel("Kind").selectOption("s3");
  await dialog.getByLabel("Endpoint").fill("s3.example.com");
  await dialog.getByLabel("Bucket").fill("home");
  await dialog.getByLabel("Access key").fill("id");
  await dialog.getByLabel("Secret key").fill("secret");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  expect(controller.sent("SetBackupTarget")[0].target).toMatchObject({ name: "cloud", place: { case: "s3", value: { endpoint: "s3.example.com", bucket: "home", accessKey: "id", secretKey: "secret" } } });
  await page.getByRole("button", { name: "Add target" }).click();
  await expect(dialog.getByLabel("Name")).toHaveValue("");
  await dialog.getByLabel("Kind").selectOption("s3");
  await expect(dialog.getByLabel("Secret key")).toHaveValue("");
});

test("a removal names the number of stacks whose backups are lost", async ({ page }) => {
  const controller = clusterIn("fresh").on(BackupService.method.removeBackupTarget, () => ({}));
  await controller.attach(page);
  await page.goto("/backups");
  await page.getByRole("button", { name: "Remove" }).click();
  await expect(page.getByText("the keys for the backups of 1 stack.")).toBeVisible();
  await page.getByRole("dialog").getByRole("button", { name: "Remove" }).click();
  await expect.poll(() => controller.sent("RemoveBackupTarget")).toMatchObject([{ name: "usb", repositories: 1 }]);
});

test("a manifest that changes only the backups can be applied", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "notes", node: "arch", revision: 3n, changesBackup: true, workloads: [{ name: "web", change: 1 }] }] }))
    .on(StackService.method.apply, () => ({ jobIds: [] }));
  await controller.attach(page);
  await page.goto("/apply?stack=notes");
  await page.getByRole("button", { name: "Show plan" }).click();
  await expect(page.getByText("The backups of the stack change")).toBeVisible();
  await page.getByRole("button", { name: "Apply this plan" }).click();
  await expect(page.getByText("The change needs no job.")).toBeVisible();
});

test("one file comes out of a backup", async ({ page }) => {
  const controller = clusterIn("fresh").onStream(BackupService.method.downloadBackupFile, () => ["first ", "second"].map((text) => ({ data: new TextEncoder().encode(text) })));
  await controller.attach(page);
  await page.goto("/backups/notes");
  await page.getByRole("link", { name: /files of/ }).first().click();
  await expect(page.getByRole("button", { name: "Download manifest.yaml" })).toBeVisible();
  await expectUsable(page);
  await page.getByRole("link", { name: "notes-db/" }).click();
  await expect(page.getByRole("row", { name: /archive-2025.tar/ })).toContainText("Too large");
  await expect(page.getByText("A file above 1 GiB")).toBeVisible();
  await expect(page.getByRole("button", { name: "Download archive-2025.tar" })).toBeHidden();
  await expect(page.getByRole("button", { name: "Download latest" })).toBeHidden();
  await expectUsable(page);
  const saved = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download notes.db" }).click();
  const file = await saved;
  expect(file.suggestedFilename()).toBe("notes.db");
  expect(await readFile(await file.path(), "utf8")).toBe("first second");
  expect(controller.sent("DownloadBackupFile")).toMatchObject([{ stack: "notes", path: "notes-db/notes.db" }]);
  await page.goBack();
  await expect(page.getByRole("button", { name: "Download manifest.yaml" })).toBeVisible();
});

test("a download that fails saves nothing", async ({ page }) => {
  const controller = clusterIn("fresh").onStream(BackupService.method.downloadBackupFile, () => new Refusal("unavailable", "the agent ended the stream"));
  await controller.attach(page);
  let downloads = 0;
  page.on("download", () => downloads++);
  await page.goto("/backups/notes/backup-3?path=notes-db");
  await page.getByRole("button", { name: "Download notes.db" }).click();
  await expect(page.getByText("the agent ended the stream")).toBeVisible();
  expect(downloads).toBe(0);
  await page.goto("/backups/notes/backup-3?path=gone");
  await expect(page.getByText('the backup has no "gone"')).toBeVisible();
  await expectUsable(page);
});
