import { expect, test } from "@playwright/test";

import { WorkloadService } from "../src/gen/firekeeper/v1/workload_pb";
import { clusterIn } from "./controller";
import { expectUsable } from "./usable";

test("several changes of variables need one save", async ({ page }) => {
  const controller = clusterIn("fresh").on(WorkloadService.method.draftVariables, () => ({
    variables: [
      { name: "LOG_LEVEL", value: "info" },
      { name: "SMTP_TOKEN", value: "t0ken", isSecret: true },
    ],
    warnings: ["these references have no value in the text, so they are empty: $HOST"],
  }));
  await controller.attach(page);
  await page.goto("/workloads/w-web?tab=variables");
  const dialog = page.getByRole("dialog");
  const row = (name: string) => page.getByRole("row").filter({ hasText: name });

  await page.getByRole("button", { name: "Add variable" }).click();
  await dialog.getByRole("button", { name: "Add to changes" }).click();
  await expect(dialog.getByText("Enter a name")).toBeVisible();
  await dialog.getByLabel("Name").fill("REGION");
  await dialog.getByLabel("Value").fill("eu");
  await expectUsable(page, "[role=dialog]");
  await dialog.getByRole("button", { name: "Add to changes" }).click();
  await expect(row("REGION")).toContainText("New, not saved yet");

  await row("DATABASE_PASSWORD").getByRole("button", { name: "Edit" }).click();
  await expect(dialog.getByText("notes/db gets the new value")).toBeVisible();
  await dialog.getByLabel("Value", { exact: true }).fill("s3cret");
  await dialog.getByRole("button", { name: "Add to changes" }).click();
  await expect(row("DATABASE_PASSWORD")).toContainText("New secret value");
  await expect(page.getByText("s3cret")).toHaveCount(0);

  await row("PUBLIC_URL").getByRole("button", { name: "Remove" }).click();
  await expect(row("PUBLIC_URL")).toContainText("Will be removed");

  // A value that the workload has already is no change.
  await page.getByRole("button", { name: "Paste .env" }).click();
  await dialog.getByLabel("Content").fill("LOG_LEVEL=info\nSMTP_TOKEN=t0ken\nURL=$HOST");
  await dialog.getByRole("button", { name: "Add to changes" }).click();
  await expect(page.getByText("they are empty: $HOST")).toBeVisible();
  await expect(page.getByText("4 changes")).toBeVisible();

  // Another tab keeps the changes.
  await page.getByRole("tab", { name: "Logs" }).click();
  await page.getByRole("tab", { name: "Variables" }).click();
  await expect(page.getByText("4 changes")).toBeVisible();
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}-changes.png`, fullPage: true });
  await row("REGION").getByRole("button", { name: "Undo" }).click();
  await page.getByRole("button", { name: "Save and restart" }).click();
  await expect(page.getByRole("region", { name: "Changes" })).toBeHidden();
  const [request] = controller.sent("SetVariables");
  expect(request.target).toMatchObject({ workloadId: "w-web", expectedGeneration: 3n });
  expect(request.changes.map(({ name, to }: { name: string; to: { case: string } }) => `${name} ${to.case}`).sort()).toEqual(["DATABASE_PASSWORD secretValue", "PUBLIC_URL remove", "SMTP_TOKEN secretValue"]);
});
