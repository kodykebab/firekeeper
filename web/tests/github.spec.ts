import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { expect, test } from "@playwright/test";

import { DeployService, DeployState } from "../src/gen/firekeeper/v1/deploy_pb";
import { GitHubService } from "../src/gen/firekeeper/v1/github_pb";
import { Database, PlannedChange, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn, Refusal } from "./controller";
import { expectUsable } from "./usable";

const id = "4f1c9a27d03be65f8a1190cc7be2d4583f60a1e7";

test("a failed commit shows its reason and its log, and builds again", async ({ page }) => {
  let building = false;
  const failed = {
    id: "d-1", state: DeployState.FAILED, problem: "the command 'npm run build' returned a non-zero code: 1", actor: "mira/shop@4f1c9a2",
    commit: { repository: "mira/shop", id, title: "Pay by card", author: "Mira" }, at: timestampFromMs(Date.now() - 90_000), endedAt: timestampFromMs(Date.now() - 30_000),
  };
  const controller = clusterIn("fresh")
    .on(DeployService.method.list, () => ({ deploys: [failed], commit: { repository: "mira/shop", directory: "apps/web", id, building, problem: failed.problem } }))
    .on(DeployService.method.buildCommit, () => {
      building = true;
      return {};
    });
  await controller.attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByRole("link", { name: "4f1c9a2" }).first()).toHaveAttribute("href", `https://github.com/mira/shop/commit/${id}`);
  await expect(page.getByRole("cell", { name: "4f1c9a2 Pay by card" })).toBeVisible();
  await expect(page.getByText("non-zero code: 1").first()).toBeVisible();
  await expect(page.getByText("fk deploy notes/shop")).toBeHidden();
  await page.getByRole("button", { name: "Show log" }).click();
  await expect(page.getByLabel("Build log")).toContainText("error TS2304");
  await expect(page.getByText("took 1 min")).toBeVisible();
  await expectUsable(page);
  await page.getByRole("button", { name: "Build the newest commit" }).click();
  await expect(page.getByText("Building the newest commit")).toBeVisible();
  expect(controller.sent("BuildCommit")).toMatchObject([{ workloadId: "w-shop" }]);
});

test("a build that runs shows its log and can be stopped", async ({ page }) => {
  let state = DeployState.RUNNING;
  const controller = clusterIn("fresh")
    .on(DeployService.method.list, () => ({ deploys: [{ id: "d-9", state, actor: "laptop", node: "arch", at: timestampFromMs(Date.now() - 65_000), problem: state === DeployState.STOPPED ? "laptop stopped this build" : "" }] }))
    .on(DeployService.method.stopDeploy, () => {
      state = DeployState.STOPPED;
      return {};
    });
  await controller.attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByRole("heading", { name: "Building now" })).toBeVisible();
  await expect(page.getByLabel("Build log")).toContainText("RUN npm run build");
  await expectUsable(page);
  await page.getByRole("button", { name: "Stop build" }).click();
  await expect(page.getByText("laptop stopped this build")).toBeVisible();
  // The log stays open after the end.
  await expect(page.getByLabel("Build log")).toContainText("RUN npm run build");
  await page.getByRole("button", { name: "Close log" }).click();
  await expect(page.getByLabel("Build log")).toBeHidden();
  expect(controller.sent("StopDeploy")).toMatchObject([{ deployId: "d-9" }]);
});

test("pull request tests have their own results and logs without a version", async ({ page }) => {
  const commit = { repository: "mira/shop", id, title: "Try a change", pullRequest: 17 };
  const controller = clusterIn("fresh").on(DeployService.method.list, () => ({
    commit: { repository: "mira/shop", branch: "main", id },
    pullTests: [{ id: "test-17", commit, state: DeployState.SUCCEEDED, at: timestampFromMs(Date.now()) }],
  }));
  await controller.attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByRole("link", { name: "#17" })).toHaveAttribute("href", "https://github.com/mira/shop/pull/17");
  await expect(page.getByText("Passed", { exact: true })).toBeVisible();
  await expect(page.getByText("Earlier version")).toBeHidden();
  await expect(page.getByRole("button", { name: "Roll back" })).toBeHidden();
  await page.getByRole("button", { name: "Show log" }).click();
  await expect(page.getByRole("heading", { name: "Test log" })).toBeVisible();
  await expect(page.getByLabel("Build log")).toContainText("error TS2304");
  await expectUsable(page);
});

test("a failed rollout keeps the database warning after command success", async ({ page }) => {
  const deploy = { id: "d-4", current: true, image: "app", beforeDeploy: "succeeded", state: DeployState.SUCCEEDED, at: timestampFromMs(Date.now()) };
  await clusterIn("blocked").on(DeployService.method.list, () => ({ deploys: [deploy] })).attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByText(/Rolling back the image cannot undo them/)).toBeVisible();
  await expectUsable(page);
});

test("an interrupted pre-deploy command warns about the database", async ({ page }) => {
  const deploy = { id: "d-5", beforeDeploy: "unknown", state: DeployState.INTERRUPTED, problem: "The command may have run. Check the database before another deploy.", at: timestampFromMs(Date.now()) };
  await clusterIn("fresh").on(DeployService.method.list, () => ({ deploys: [deploy] })).attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByText(/Check the database before another deploy/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Roll back" })).toBeHidden();
  await expectUsable(page);
});

test("a wait for GitHub shows the missing result and its deadline", async ({ page }) => {
  const commit = { repository: "mira/shop", id, waitingFor: "workflow ci.yml (queued)", waitUntil: timestampFromMs(Date.now() + 60_000) };
  await clusterIn("fresh").on(DeployService.method.list, () => ({ commit })).attach(page);
  await page.goto("/workloads/w-shop?tab=deployments");
  await expect(page.getByText("Waiting for GitHub")).toBeVisible();
  await expect(page.getByText("workflow ci.yml (queued)")).toBeVisible();
  await expect(page.getByText("Wait until")).toBeVisible();
  await expect(page.getByText(/Deployed /)).toBeHidden();
  await expectUsable(page);
});

const shop = {
  hasDockerfile: true, port: 3000, memoryMib: 512, needs: [{ database: Database.POSTGRES, file: "package.json" }],
  compose: { name: "compose.yaml", content: "services: { web: { build: . } }" },
};

test("a repository becomes an app with a database", async ({ page }) => {
  let taken = true;
  const controller = clusterIn("fresh")
    .on(GitHubService.method.inspect, ({ directory }) => (directory ? shop : { memoryMib: 512, directories: ["apps", "site"] }))
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "shop", node: "arch", revision: taken ? 2n : 0n, workloads: [{ name: "web", change: PlannedChange.CREATE }, { name: "postgres", change: PlannedChange.CREATE }] }] }))
    .on(StackService.method.get, () => ({ stack: { name: "shop", workloads: [{ id: "w-db", name: "postgres" }, { id: "w-shop", name: "web" }] } }));
  await controller.attach(page);
  await page.goto("/");
  await page.getByRole("link", { name: "New app" }).click();
  await page.getByRole("button", { name: "Look at the repository" }).click();
  await expect(page.getByText("Enter a repository, such as owner/name.")).toBeVisible();
  await expectUsable(page);
  await page.getByLabel("Repository on GitHub").fill("https://github.com/mira/shop.git");
  await page.getByRole("button", { name: "Look at the repository" }).click();
  await expect(page.getByText("There is nothing to build here")).toBeVisible();
  await page.getByRole("button", { name: "apps" }).click();

  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("shop");
  await expect(page.getByLabel("Port", { exact: true })).toHaveValue("3000");
  await expect(page.getByLabel("PostgreSQL")).toBeChecked();
  await expect(page.getByText("package.json has a client for it")).toBeVisible();
  await expect(page.getByLabel("Redis (Valkey)")).not.toBeChecked();
  await expect(page.getByLabel("Backup every night")).toHaveValue("usb");
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}-newapp.png`, fullPage: true });
  await page.getByRole("button", { name: "Deploy" }).click();
  await expect(page.getByText("The stack shop exists already")).toBeVisible();
  expect(controller.sent("Apply")).toHaveLength(0);
  taken = false;
  await page.getByRole("button", { name: "Deploy" }).click();
  await expect(page).toHaveURL(/w-shop\?tab=deployments$/);
  const [request] = controller.sent("Apply");
  expect(request.databases).toMatchObject([{ stack: "shop", workload: "web", database: Database.POSTGRES, backupTarget: "usb" }]);
  expect(JSON.parse(request.manifest)).toEqual({
    apiVersion: "firekeeper/v1", kind: "Stack", name: "shop",
    workloads: { web: { container: { build: { github: "mira/shop", directory: "apps" }, memory: "512Mi" }, health: { tcp: 3000 } } },
  });
});

test("an app without a Dockerfile gets its port", async ({ page }) => {
  const controller = clusterIn("empty")
    .on(GitHubService.method.inspect, () => ({ language: "Go", port: 8080, memoryMib: 512, needs: [{ database: Database.REDIS, file: "go.mod" }] }))
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "api", node: "arch" }] }));
  await controller.attach(page);
  await page.goto("/new");
  await page.getByLabel("Repository on GitHub").fill("mira/api");
  await page.keyboard.press("Enter");
  await expect(page.getByText("found Go and no Dockerfile")).toBeVisible();
  await expect(page.getByText("a broken disk loses the data")).toBeVisible();
  await page.getByLabel("Address (optional)").fill("api.local");
  await page.getByLabel("Tests (optional)").fill("go vet ./...\n\n go test ./...\n");
  await page.getByRole("button", { name: "Deploy" }).click();
  await expect(page.getByText("Tests need both the commands and an image.")).toBeVisible();
  await page.getByLabel("Image for the tests").fill("golang:1.27");
  await page.getByLabel("Required GitHub workflows").fill("ci.yml\n lint.yaml");
  await page.getByLabel("Required commit statuses").fill("external-tests");
  await page.getByLabel("GitHub timeout").fill("45m");
  await page.getByLabel("Pre-deploy command").fill("npm\nrun\nmigrate");
  await page.getByLabel("Command timeout").fill("2m");
  await expect(page.getByText("gets an empty database of its own")).toBeVisible();
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}-newapp-tests.png`, fullPage: true });
  await page.getByRole("button", { name: "Deploy" }).click();
  await expect.poll(() => controller.sent("Apply").length).toBe(1);
  const [request] = controller.sent("Apply");
  expect(request.databases).toMatchObject([{ database: Database.REDIS, backupTarget: "" }]);
  expect(JSON.parse(request.manifest).workloads.web).toMatchObject({ container: { build: { buildpacks: true, before_deploy: { run: ["npm", "run", "migrate"], timeout: "2m" }, wait_for: { workflows: ["ci.yml", "lint.yaml"], statuses: ["external-tests"], timeout: "45m" }, tests: { image: "golang:1.27", run: ["go vet ./...", "go test ./..."], databases: ["redis"] } }, env: { PORT: "8080" } }, route: { host: "api.local", port: 8080 } });
});

test("a compose file of a repository opens the import", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(GitHubService.method.inspect, () => shop)
    .on(StackService.method.draftImport, () => ({ manifest: "name: shop\n", notes: ["web: left out expose"] }));
  await controller.attach(page);
  await page.goto("/new");
  await page.getByLabel("Repository on GitHub").fill("mira/shop");
  await page.getByRole("button", { name: "Look at the repository" }).click();
  await page.getByRole("link", { name: "Import the whole file" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("Compose file", { exact: true })).toHaveValue("services: { web: { build: . } }");
  await expectUsable(page, "[role=dialog]");
  await dialog.getByRole("button", { name: "Import" }).click();
  await expect(page.getByText("web: left out expose")).toBeVisible();
  expect(controller.sent("DraftImport")).toMatchObject([{ repository: "mira/shop" }]);
});

test("a directory of functions becomes an app that sleeps", async ({ page }) => {
  const controller = clusterIn("fresh")
    .on(GitHubService.method.inspect, () => ({ functions: true, port: 8080, memoryMib: 128 }))
    .on(StackService.method.plan, () => ({ stacks: [{ stack: "tools", node: "arch", workloads: [{ name: "web", change: PlannedChange.CREATE }] }] }));
  await controller.attach(page);
  await page.goto("/new");
  await page.getByLabel("Repository on GitHub").fill("mira/tools");
  await page.keyboard.press("Enter");
  await expect(page.getByText("Firekeeper found functions.")).toBeVisible();
  await expectUsable(page);
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect.poll(() => controller.sent("Apply").length).toBe(1);
  expect(JSON.parse(controller.sent("Apply")[0].manifest).workloads.web).toMatchObject({
    container: { build: { github: "mira/tools", functions: true }, memory: "128Mi", env: { PORT: "8080" } }, idle: { freeze_after: "5m", stop_after: "1h" },
  });
});

test("a private repository leads to the settings", async ({ page }) => {
  const problem = "GitHub shows no repository mira/secret. A private one needs a token that can read it";
  await clusterIn("fresh").on(GitHubService.method.inspect, () => new Refusal("invalid_argument", problem)).attach(page);
  await page.goto("/new");
  await page.getByLabel("Repository on GitHub").fill("mira/secret");
  await page.getByRole("button", { name: "Look at the repository" }).click();
  await expect(page.getByText(problem)).toBeVisible();
  await page.getByRole("link", { name: "Open the settings" }).click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Settings");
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
  await expect(dialog.getByText(/read access to Pull requests/)).toBeVisible();
  await expect(dialog.getByText(/Read and write only to publish/)).toBeVisible();
  await dialog.getByLabel("Token").fill("example-token");
  await expectUsable(page);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("button", { name: "Remove token" })).toBeVisible();
  expect(token).toBe("example-token");
});

test("the settings turn the commit statuses on and show why GitHub refuses them", async ({ page }) => {
  const problem = "GitHub takes no status for mira/shop. The token needs the permission Commit statuses with Read and write";
  let enabled = false;
  const controller = clusterIn("fresh")
    .on(GitHubService.method.get, () => ({ connected: true, commitStatuses: enabled, statusProblems: enabled ? [problem] : [] }))
    .on(GitHubService.method.setCommitStatuses, (request) => {
      enabled = request.enabled;
      return {};
    });
  await controller.attach(page);
  await page.goto("/settings");
  await page.getByRole("button", { name: "Turn commit statuses on" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Everybody who can see the repository sees the names")).toBeVisible();
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}-statuses-dialog.png` });
  await dialog.getByRole("button", { name: "Turn on", exact: true }).click();
  await expect(page.getByText(problem)).toBeVisible();
  await expectUsable(page);
  if (process.env.SCREENSHOTS) await page.getByText(problem).scrollIntoViewIfNeeded().then(() => page.screenshot({ path: `${process.env.SCREENSHOTS}/${test.info().project.name}-statuses.png` }));
  await page.getByRole("button", { name: "Turn commit statuses off" }).click();
  await dialog.getByRole("button", { name: "Turn off", exact: true }).click();
  await expect(page.getByText("Commit statuses are on.")).toHaveCount(0);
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
