# Web walkthroughs

These silent clips use a real single-node installation with rootless Podman. Each step pauses for reading. Switch appearances in [Settings](command-line.md#choose-the-web-ui) after saving any edits.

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
