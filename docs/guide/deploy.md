# Deploy an app

`fk deploy` builds an app from a directory and runs it. You need no account at an image registry. Firekeeper can also deploy [each new commit of a repository on GitHub](#deploy-from-github).

## 1. Choose a node for the images

One node keeps the images of all apps. Create a directory there:

```sh
sudo install -d -o firekeeper -g firekeeper -m 700 /srv/firekeeper-images
```

Add it to `/etc/firekeeper/agent.yaml` on this node, then restart the agent with `sudo systemctl restart firekeeper-agent`:

```yaml
images: /srv/firekeeper-images
```

The other nodes need no setting. They get the images from this node on TCP port 7444, so they must reach that port.

## 2. Create and deploy the app

Run this in the directory of the app. `--memory` creates the app, and the build follows:

```sh
fk deploy shop/web --node homelab --memory 256Mi --port 8080 --host shop.local
```

| Flag | Meaning |
| --- | --- |
| `--memory` | The hard memory limit. Without this flag, `fk deploy` creates nothing. |
| `--node` | The node that runs the app. Without it, [Firekeeper chooses one](manifest.md#automatic-choice-of-the-node), and an existing stack keeps its node. |
| `--port` | The port of the app. The new version counts as healthy when this port answers. |
| `--host` | An [address for the browser](routes.md). It needs `--port`. |
| `--test`, `--test-image` | Commands that [must succeed before each build](#test-each-version-before-the-build), and the image that runs them. |
| `--database` | Creates a [database](apps.md#add-a-database-to-your-app) for the app, `postgres` or `redis`. |

Without `--port`, the port in the `EXPOSE` line of the Dockerfile counts. `fk deploy` also names each database that your source has a client for.

Only an admin can create an app. When the first build fails, the app stays with the reason `NOT_DEPLOYED`. Repair the source and run the same command again.

`fk export shop` prints the manifest of the new app. Use it to change the settings later.

### Start from a manifest

A manifest can set more than the flags. Use `build` instead of `image` in the [manifest](manifest.md#containers):

```yaml
apiVersion: firekeeper/v1
kind: Stack
name: shop
node: homelab
workloads:
  web:
    container:
      build: { dockerfile: Dockerfile }
      memory: 256Mi
    health: { http: { port: 8080, path: / } }
```

```sh
fk apply -f shop.yaml
```

The workload now waits with the reason `NOT_DEPLOYED`.

### Deploy without a Dockerfile

A new app without a Dockerfile gets `build: { buildpacks: true }` in its manifest. [Cloud Native Buildpacks](https://paketo.io/docs/) then find out the language from files such as `package.json`, `go.mod`, `requirements.txt`, `pom.xml` or `Gemfile`, and build an image whose app does not run as root.

- `--port` also sets the variable `PORT`, because most of these apps listen there. In a manifest, set it with `env`.
- When the start command is not clear, add a file `Procfile` with a line such as `web: gunicorn --bind 0.0.0.0:$PORT app:app`.
- `env` below `build` sets [variables for the buildpacks](https://paketo.io/docs/howto/configuration/), such as `build: { buildpacks: true, env: { BP_NODE_VERSION: "22" } }`. The app does not see them, and they count from the next build on. Do not put secrets there, because everybody who sees the stack can read them.
- The first build downloads 1.7 GB, and the node keeps these 6 GB for the next ones. Each build downloads the packages of the app again.

Add a Dockerfile for full control, and change the manifest to `build: {}`.

## 3. Deploy a new version

Run this in the directory of the app:

```sh
fk deploy shop/web
fk forward shop/web 8080
```

`fk deploy` sends the directory to a node, shows the log of the build, and waits until the new version runs. A failed build changes nothing. [How Firekeeper switches versions](manifest.md#updates) depends on the volumes and host ports of the app.

An app without volumes and `ports` runs twice for a short time, the old version and the new one. `fk deploy` warns when the node has no memory for both, and continues.

A later `fk apply` keeps the deployed image. A changed file in the directory needs a new `fk deploy`.

## Run a command before switching versions

Use `before_deploy` for a database migration that works with both versions of the app. Firekeeper refuses the deployment if the agent on the app node cannot run the command. [Upgrade the cluster](upgrade.md) before enabling it.

```yaml
container:
  memory: 256Mi
  build:
    before_deploy:
      run: [npm, run, migrate]
      timeout: 10m
```

For a new app, use `fk deploy shop/web --memory 256Mi --before-deploy npm --before-deploy-arg run --before-deploy-arg migrate --before-deploy-timeout 10m`. In the web UI, enter the executable and each argument on separate lines. Firekeeper runs them directly without a shell. Keep secrets out of the command.

- After the build, the app node runs one temporary container with the new image. The old app keeps serving. Allow memory for both. The command gets the app’s environment, secrets and network, without host ports or data mounts. A preview uses only its own settings. Pull request tests without a preview run no command.
- Exit code zero allows the [usual switch](manifest.md#updates). For an app with a volume or host port, the old container stops only after the command succeeds. A build of the current image and a rollback skip the command.
- A nonzero exit or a timeout leaves the current image in place. The default ten minutes includes fetching the image. The agent requests a graceful stop. If the command keeps running, check the app node. Firekeeper never forces the stop.
- `fk deploys shop/web` and **Deployments** show the result. The build log omits command output because the command can read secrets. Once the command starts, stopping the build cannot cancel it.
- If the controller cannot confirm the result, automatic GitHub deploys pause for the app. Check the command container and the database migration history. Only when another run is safe, request a fresh deploy with `fk deploy shop/web` or **Build the newest commit**. For a local directory, send it again explicitly.

**A failed deployment can leave database changes behind.** A command can change data before it fails. It can also succeed before a GitHub check changes or the new version fails its health check. Rolling back the image leaves those changes in place. Make migrations safe to repeat and keep the old version compatible until the rollout succeeds.

## Test each version before the build

Firekeeper can run the tests of the app before each build. When a test fails, nothing is built and the old version continues to run. Add an image and the commands to the [manifest](manifest.md#containers):

```yaml
container:
  build:
    github: mira/shop
    tests:
      image: node:26
      run: [npm ci, npm test]
      env: { LOG_LEVEL: warn, CI: true }
  memory: 256Mi
```

For a new app, `fk deploy` has the flags `--test-image node:26 --test "npm ci" --test "npm test"`, and the page **New app** has the same fields.

- Firekeeper also [tests pull requests](#test-a-pull-request) from the same repository, even without previews.
- The tests run before each build: for `fk deploy DIRECTORY`, for a new commit, and for a [preview](#preview-a-pull-request). A rollback needs no build, so it runs no tests.
- Each command starts in the directory of the app, in a shell of its own. The commands share their files, and the first one that fails ends the build. Its output is in the [log of the build](#follow-a-build).
- The image needs a shell and the tools of the tests. The commands run as root.
- The tests see the same files as the build, so a line such as `tests/` in `.dockerignore` hides them. Some tools then report success, although no test ran. Look at the log of the first run. Files that the tests write do not get into the image of the app.
- The tests reach the internet, but not the node or your local network. They do not get the variables and the secrets of the app, except the addresses of [their databases](#give-the-tests-a-database). `env` has their own variables, which everybody who sees the stack can read.
- The tests and the build together have the [time limit of a build](#change-the-limits-of-a-build). The tests can use the same memory as a build.
- A commit that fails its tests does not run again by itself. `fk deploy shop/web` tests it again, and so does a change of the tests in the manifest.
- [Upgrade the cluster](upgrade.md) before enabling tests. Firekeeper refuses an image from an older agent that skips the tests.

The node keeps the images of the tests and of their databases for the next run. `docker image prune --all` removes them, together with every other image that no container uses.

### Give the tests a database

Name the databases of the stack that the tests need. Each run starts an empty copy of them and deletes it afterwards. The tests never reach the real database:

```yaml
tests:
  image: node:26
  run: [npm ci, npm run migrate, npm test]
  databases: [postgres]
```

When you create a new app with a database and with tests, Firekeeper adds this line.

- A name in `databases` is a workload of the same stack that runs an image, such as the ones from `fk database add`. It cannot be a task or an app with `build`.
- The copy has the image, the settings and the memory limit of the workload, but empty volumes. All its secrets get new random values, which exist only for this run.
- The tests get each variable of the app that holds a password of the database or its address, such as `DATABASE_URL`, with the new password in it. An address counts only when it is a URL with the name of the workload as its host. Firekeeper reads only variables that come from a secret. Set others in `env`, such as `DB_HOST: postgres`.
- The tests start when each copy passes its health check. A copy that does not work ends the build.
- In a [preview](#preview-a-pull-request), the variables come from the secrets of the preview. Without these secrets, the tests get no address.

## Deploy functions

A function is one JavaScript or TypeScript file that answers at its own address. Firekeeper runs all functions of a directory in one small container, which [sleeps](manifest.md#idle-workloads) while nobody calls them.

```ts
// api/greet.ts answers at /api/greet
export default async function (request: Request) {
  const name = new URL(request.url).searchParams.get("name");
  return { hello: name };
}
```

```sh
fk deploy tools/functions ./functions --memory 128Mi --host tools.local
```

- A function gets a [`Request`](https://developer.mozilla.org/docs/Web/API/Request) and returns a [`Response`](https://developer.mozilla.org/docs/Web/API/Response), a text, or an object that becomes JSON. Without a result, the answer is empty.
- `index.js` answers at the address of its directory. Files and directories that start with `_` or `.` have no address, so put shared code there. Tests such as `greet.test.ts` have none either.
- With a `package.json`, the build installs its packages. With a `package-lock.json`, it installs exactly these versions.
- Node.js 26 runs the files. It removes the types of TypeScript and does not check them. An `import` needs the whole file name, such as `"../_lib/names.ts"`, and an `enum` does not work.
- A mistake in the syntax fails the build. An error in a call gives the status 500, and `fk logs tools/functions` shows the reason.
- All functions of the directory share the memory limit and the [variables](manifest.md#variables).
- Everybody who reaches the address can call a function. Check a secret in the function before you make it [public](routes.md).
- `calls` in the manifest [starts a function at set times](tasks.md#call-an-app-that-already-runs).
- The node needs a 64-bit processor.

`fk deploy` finds out by itself that a directory has functions when it has such files, no Dockerfile and no start command. `--functions` says so explicitly. In a manifest, use `build: { functions: true }`, also together with `github`.

## Deploy from GitHub

With a repository, Firekeeper looks for new commits by itself. It needs no webhook and no public address.

In the web UI, choose **New app** and enter the repository. Firekeeper reads it and suggests how to build the app, its port and its databases. Correct what is wrong, and choose **Deploy**. When the repository has a compose file, you can [import the whole file](import.md) instead. Its services with `build` then follow the new commits too.

In a terminal, run:

```sh
fk deploy shop/web --github mira/shop --memory 256Mi --port 8080
```

| Flag | Meaning |
| --- | --- |
| `--github` | The repository, as `owner/name`. |
| `--branch` | The branch. Without it, the default branch of the repository. |
| `--directory` | The directory of the app, when the repository has more than one. |
| `--buildpacks` | Build [without a Dockerfile](#deploy-without-a-dockerfile), although the repository has one. |

In a manifest, the same settings are in `build`:

```yaml
container:
  build: { github: mira/shop, branch: main, directory: apps/web }
  memory: 256Mi
```

Only an admin of the cluster can choose a repository, because the token below can read more than one.

Without an account, Firekeeper waits at least 10 minutes between polls of public repositories. GitHub allows 60 calls an hour. Firekeeper budgets one call per branch and pull request list, plus one each for workflows and statuses per app that requires them. Above 10 calls it waits one minute per call. Downloads, final checks and extra pages also count toward the limit. For a private repository, or to look every minute, add a token:

1. On GitHub, open **Settings > Developer settings > Fine-grained tokens** and create a token.
2. Select only the repositories of your apps. Grant **Contents** read access and add only the permissions you need below.
3. Run `fk github connect` and paste the token at the prompt, or use **Settings > Connections > GitHub** in the web UI.

| Feature | Repository permission | Access |
| --- | --- | --- |
| Read the source | Contents | Read-only |
| [Test pull requests](#test-a-pull-request) or [create previews](#preview-a-pull-request) | Pull requests | Read-only |
| [Wait for workflows](#wait-for-github) | Actions | Read-only |
| [Wait for commit statuses](#wait-for-github) | Commit statuses | Read-only |
| [Publish results on GitHub](#show-the-result-on-github) | Commit statuses | Read and write |

`fk deploys shop/web` shows the commit, and why it does not run. It also lists [every build](#follow-a-build). These rules apply:

- A failed build changes nothing, and you get a [message](messages.md). The next commit starts a new build. `fk deploy shop/web` builds the newest commit again.
- When no node can build, Firekeeper tries again at its next look. After a build that a node could not finish, it waits 10 minutes.
- After `fk rollback`, the old version stays until the next commit.
- `fk deploy shop/web DIRECTORY` deploys a directory of your computer instead, until the next commit.
- Submodules and files in Git LFS are not part of the source.

Check the connection with `fk github status`. Run `fk github disconnect` to remove the token from the controller. Revoke the token on GitHub if you no longer need it.

### Wait for GitHub

Add `wait_for` to a GitHub build to require results for the exact commit. Choose at least one workflow file in `.github/workflows/` or one commit status context. For a token, give **Actions** read access for workflows and **Commit statuses** read access for statuses.

```yaml
container:
  memory: 256Mi
  build:
    github: mira/shop
    branch: main
    wait_for:
      workflows: [ci.yml]
      statuses: [external-tests]
      timeout: 45m
```

For a new app, use `fk deploy shop/web --github mira/shop --branch main --memory 256Mi --wait-workflow ci.yml --wait-status external-tests --github-timeout 45m`. Repeat either name flag to require more results. In the web UI, enter one name per line on the new app form.

- Each named result must succeed. Firekeeper uses the latest run and attempt of each workflow and the newest status per context. It ignores other results and rejects its own `firekeeper/` contexts. Individual jobs and separate check runs do not count.
- A missing, failed or unfinished result keeps the current version running. The same applies when GitHub is unreachable or refuses access. A rerun can still pass. A newer head replaces the waiting commit.
- Firekeeper checks before downloading the source and again before switching images. If a rerun blocks the switch, the image stays unused and a later success starts a fresh build. A result that changes after deployment does not roll it back.
- `fk deploys shop/web` and the app page show the first missing result or error and the deadline. The wait defaults to one hour and survives a controller restart. Allow time for polling. At the first poll after the deadline, Firekeeper marks the attempt failed. A late success alone cannot deploy it. Use `fk deploy shop/web` or **Build the newest commit** to try again with the same requirements.
- A preview needs results for its own head commit. [Pull request tests](#test-a-pull-request) without a preview still run independently. Deploying a local directory and rolling back an image do not read GitHub.

### Test a pull request

With `github` and [`tests`](#test-each-version-before-the-build) in the same build, Firekeeper tests the head commit of each open pull request from the same repository. It never runs a fork. With `branch`, only requests into that branch count. Without it, all target branches count.

- A running [preview](#preview-a-pull-request) tests the commit as part of its build. Other requests, including those beyond the preview limit, get only the tests. They create no image and leave the app and its deployment history alone.
- Firekeeper uses the commands in the saved manifest and the files of the proposed commit. The tests get the same isolation and [empty databases](#give-the-tests-a-database) as before a build.
- Each app starts at most one new test run per poll, newest requests first. A deploy can interrupt a run. Firekeeper tries interrupted runs again. A failed or stopped run waits for another commit or a change to the build settings.
- An eligible build node needs an agent that supports tests without a build. If none is available, check the nodes and [upgrade the cluster](upgrade.md).

Open **Deployments** on the app or run `fk deploys shop/web`. **Pull request tests** shows the last run for each request. Use **Show log** or `fk deploys shop/web --log --id 5F3QKX2M` with its ID. An operator can stop a run with **Stop tests** or `fk deploys shop/web --stop`. Closing the request removes its result and log.

With [commit statuses](#show-the-result-on-github) on, GitHub shows a separate mark such as `firekeeper/shop/web (tests)`. Green means the tests passed. The mark has no link or log.

### Show the result on GitHub

GitHub can show the result of each deploy next to its commit, and in the checks of the pull request:

1. Add a [token](#deploy-from-github) that has the permission **Commit statuses** with **Read and write**.
2. Run `fk github commit-statuses on`, or use the page **Settings** of the web UI.

| Mark | Meaning |
| --- | --- |
| Yellow | Firekeeper builds the commit, waits for a rerun of a required check, or starts the new version. It also stays yellow while the node is offline or the app is stopped. |
| Green | The new version runs, and its health check passes. |
| Red | The build failed or was stopped, the new version does not run, or another version replaced it before it ran. |

A build can finish while the previous version still serves requests. To verify the switch, wait for the deployment mark to turn green, open a fresh forward with `fk forward shop/web 18081:80` and check the response at `http://127.0.0.1:18081`. Substitute your app and its container port.

- Each app has its own mark, such as `firekeeper/shop/web`, and its previews share the mark `firekeeper/shop/web (preview)`. A rule for your branch can require it.
- In a private repository, the green mark links to the address of the app or its [preview](#preview-a-pull-request). The address works only where the app is reachable.
- A public repository gets no link, because everybody could read the names in your network. Everybody still sees the names of the stack and the app.
- GitHub gets no log and no reason of a failure. `fk deploys shop/web` shows both.
- A green mark stays, also when the app fails later.
- `fk github status` names each repository that refuses the marks. Firekeeper tries again after 10 minutes.

### Preview a pull request

A stack can get a copy for each open pull request, so that you try a change before you merge it. Add the number of copies to the manifest:

```yaml
name: shop
previews: 3
workloads:
  web:
    container:
      build: { github: mira/shop }
      memory: 256Mi
    route: { host: shop.local, port: 8080 }
```

Pull request 12 then runs in the stack `shop-pr-12` with the address `pr-12-shop.local`, and each new commit updates it. `fk previews shop` and the page of the stack list the copies.

A preview runs code that nobody has reviewed yet, so it is separate from the stack:

| Part of the stack | In the preview |
| --- | --- |
| Volumes | Empty ones with the same names. Firekeeper deletes them together with the preview. |
| Secrets | Another secret with `preview-` before its name, such as `preview-db-password`. Set it yourself with `fk secret set`. |
| `links`, `ports`, `lan: true` | None |
| Public addresses | None. The preview has only the address in your local network. |
| Tasks and backups | None |

These rules apply:

- Only a pull request from a branch of the same repository gets a preview. A fork gets none, because its author can be anybody.
- With more pull requests than previews, the newest ones run.
- When a pull request closes, Firekeeper removes its preview and the data of the preview. This is the only stack that it removes by itself, and the only data that it deletes. `fk rm shop-pr-12` does the same.
- A preview without room only stops, and it starts again when there is room. After `fk rm shop-pr-12`, Firekeeper does not create the preview again while the pull request is open.
- A change of the stack also changes its previews. A workload that you remove from the stack stays in them.
- A preview does not start when the directory of a new volume exists already, because another stack can own the data in it.
- A preview with volumes cannot move to another node.
- Each preview needs the memory of the whole stack. Add [`idle`](manifest.md#idle-workloads) to stop the apps that nobody uses.
- Every app of the stack with `build` needs the same `github` and `branch`. The stack can have no VM and no existing container.

## Follow a build

```sh
fk deploys                        # the newest builds of all apps
fk deploys shop/web               # the builds of one app
fk deploys shop/web --log         # the log of the newest build
fk deploys shop/web --log --id 5F3QKX2M
fk deploys shop/web --stop
```

The page of the app in the web UI has the same list in **Deployments**, and the **Overview** shows the newest ones of all apps. While a build runs, its log grows there. This is the way to follow a build that a new commit started.

- Firekeeper keeps the last 20 builds of each app, with up to 256 KiB from the end of each log. Repeated failures of the same build stay one entry. Each pre-deploy command keeps its own entry.
- A stop during the final GitHub check keeps the old image. Firekeeper remembers a stopped build across restarts and waits for a new commit, a change of build settings or an explicit retry.
- An interrupted build lost its caller or its controller before the end. It has no log.
- A log can contain what the build prints about its settings, so only an operator can read it. A viewer sees the list.

## Roll back

```sh
fk deploys shop/web
fk rollback shop/web
```

`fk rollback` returns to the version before the current one. `--to IMAGE` selects another one from the list. The configuration and the data of the app stay as they are. In the web UI, use **Roll back** in **Deployments** on the page of the app.

Firekeeper keeps the last five versions of each app. A rollback needs no build, but the node with the images must be online when the node of the app no longer has the image.

## What the build can use

- The files of the directory, without those in `.dockerignore`. Put files with passwords there, because an image can contain every file. The packed directory can have at most 512 MiB.
- 30 minutes, and half of the memory of the node, or 512 MiB if that is more. An admin can [change both](#change-the-limits-of-a-build).
- The classic builder. Features of BuildKit, such as `RUN --mount`, do not work with Docker.

Firekeeper builds on the online node with the most free memory. The node must have the same processor type as the node of the app. `--on NODE` selects a node. A node does one build at a time.

The node that builds keeps the newest image of each app for 7 days, so that the next build is faster. After a failed build on Docker, some layers can stay. `docker image prune` removes them.

## Change the limits of a build

An admin of the cluster can set the longest time and the memory for each node that builds. The page of the node in the web UI has the same form.

```sh
fk node build-limits homelab --time 1h --memory 4Gi
fk node build-limits homelab --time default
fk node show homelab
```

The next build uses the new limits. A build that needs more memory than its limit usually ends with exit code 137. A high limit can take memory from the apps on the node.
