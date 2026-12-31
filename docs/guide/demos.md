# Web walkthroughs

[Watch the launch video](../media/firekeeper-launch.mp4) (30 seconds, music) or [follow the two-minute tour](../media/firekeeper-tour.mp4) (silent, with on-screen instructions). Both show Firekeeper v0.5.0 on one Debian host with rootless Podman.

| Time in the tour | What to try |
| --- | --- |
| 0:06 | Check the host with `fk doctor` and open Carbon with `fk ui`. |
| 0:18 | Review the [nginx manifest](quick-start.md#4-run-a-stack), apply the plan and check port 8080. |
| 0:54 | [Deploy from a Dockerfile](deploy.md#2-create-and-deploy-the-app) with an [image directory](deploy.md#1-choose-a-node-for-the-images) and a [router](routes.md). |
| 1:02 | Save your edits, then [switch to Bonfire](command-line.md#choose-the-web-ui). The shrine shows the same two running apps. |
| 1:19 | Read the failed build log, check the running version and deploy the fix. |

The tour shortens waits and terminal output. The shorter clips below show each workflow separately.

## Run your first app

[View the running stack](../media/running.png) · [Watch Carbon (MP4)](../media/first-app.mp4) · [Open the GIF](../media/first-app.gif)

1. Start with an approved online node named `homelab` and port 8080 free. If setup already installed `hello`, skip to step 4.
2. In **New app**, choose **a manifest**. Paste the [hello manifest](quick-start.md#4-run-a-stack).
3. Select **Show plan**. Expect one new workload named `web`. Select **Apply this plan**.
4. Open **Overview** and wait for `hello` to show **Running**. Run `curl http://localhost:8080` on the host. Expect the nginx welcome page.
5. When finished, run `fk rm hello` and confirm removal.

## Investigate a failed build

[View the filtered log](../media/build-log.png) · [Watch Bonfire (MP4)](../media/failed-build.mp4) · [Open the GIF](../media/failed-build.gif)

1. Open **Overview** and follow **Review deployment** for the affected app. The example uses a disposable shop whose Dockerfile contains a failing `RUN false` step.
2. Compare **Failed** with **Current version**. Choose **Show log** beside the failed attempt.
3. Search for `false` to isolate the failing command. Correct the source before deploying again.
4. Request the shop page. The first version still responds because the replacement failed during the build. A [failed health check](concepts.md#understand-an-update) has different consequences.
