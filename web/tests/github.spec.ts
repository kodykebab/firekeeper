import { expect, test } from "@playwright/test";

import { DeployService } from "../src/gen/firekeeper/v1/deploy_pb";
import { GitHubService } from "../src/gen/firekeeper/v1/github_pb";
import { StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn } from "./controller";
import { expectUsable } from "./usable";

const id = "4f1c9a27d03be65f8a1190cc7be2d4583f60a1e7";

test("a failed commit shows its reason and its log, and builds again", async ({ page }) => {
  let building = false;
  const controller = clusterIn("fresh")
    .on(DeployService.method.list, () => ({ deploys: [], commit: { repository: "mira/shop", directory: "apps/web", id, building, problem: "the command 'npm run build' returned a non-zero code: 1" } }))
    .on(DeployService.method.getCommitLog, () => ({ log: new TextEncoder().encode("Step 4/6 : RUN npm run build\nerror TS2304\n") }))
    .on(DeployService.method.buildCommit, () => {
      building = true;
      return {};
    });
  await controller.attach(page);
  await page.goto("/workloads/w-shop");
  await expect(page.getByRole("link", { name: "4f1c9a2" })).toHaveAttribute("href", `https://github.com/mira/shop/commit/${id}`);
  await expect(page.getByText("non-zero code: 1")).toBeVisible();
  await expect(page.getByText("fk deploy notes/shop")).toBeHidden();
  await page.getByRole("button", { name: "Show build log" }).click();
  await expect(page.getByLabel("Build log")).toContainText("error TS2304");
  await expectUsable(page);
  await page.getByRole("button", { name: "Build the newest commit" }).click();
  await expect(page.getByText("Building the newest commit")).toBeVisible();
  expect(controller.sent("BuildCommit")).toMatchObject([{ workloadId: "w-shop" }]);
});

test("a repository becomes a manifest to check", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/apply");
  await page.getByRole("button", { name: "App from GitHub" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Write manifest" }).click();
  await expect(dialog.getByText("Enter a repository and a name.")).toBeVisible();
  await dialog.getByLabel("Repository", { exact: true }).fill("mira/shop");
  await dialog.getByLabel("Name of the app").fill("shop");
  await dialog.getByLabel("Port (optional)").fill("8080");
  await dialog.getByText("The repository has no Dockerfile").click();
  await expectUsable(page, "[role=dialog]");
  await dialog.getByRole("button", { name: "Write manifest" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByLabel("Manifest")).toContainText("github: mira/shop, buildpacks: true");
  await expect(page.getByLabel("Manifest")).toContainText('PORT: "8080"');
});

test("the settings save a token for GitHub", async ({ page }) => {
  let token = "";
  const controller = clusterIn("fresh")
    .on(GitHubService.method.get, () => ({ connected: !!token }))
    .on(GitHubService.method.connect, (request) => {
      token = request.token;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Add token" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Token").fill("example-token");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("button", { name: "Remove token" })).toBeVisible();
  expect(token).toBe("example-token");
});

test("a stack lists the previews of its pull requests", async ({ page }) => {
  const preview = { repository: "mira/shop", url: "https://pr-12-shop.local" };
  await clusterIn("fresh")
    .on(StackService.method.get, () => ({
      stack: {
        name: "shop", node: "arch", revision: 4n, maximumPreviews: 2,
        previews: [
          { ...preview, stack: "shop-pr-13", pullRequest: 13, title: "Pay by card", problem: "shop-pr-13/db needs the secret preview-db-password, which does not exist" },
          { ...preview, stack: "shop-pr-12", pullRequest: 12, title: "Faster search" },
          { ...preview, stack: "shop-pr-9", pullRequest: 9, title: "New footer", closed: true },
        ],
      },
    }))
    .attach(page);
  await page.goto("/stacks/shop");
  await expect(page.getByRole("link", { name: "#12 Faster search" })).toHaveAttribute("href", "https://github.com/mira/shop/pull/12");
  await expect(page.getByText("needs the secret preview-db-password")).toBeVisible();
  await expect(page.getByText("Stopped", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "pr-12-shop.local" })).toHaveCount(2);
  await expectUsable(page);
});
