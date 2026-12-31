# Web walkthroughs

[Watch the one-minute launch video](../media/firekeeper-launch.mp4) with music or [take the two-minute tour](../media/firekeeper-tour.mp4) with silent, on-screen instructions. The tour follows two apps across two Debian nodes running rootless Podman with Firekeeper v0.5.0.

| Time | Follow along |
| --- | --- |
| 0:04 | Run `fk ui` to see both nodes in Carbon. |
| 0:09 | [Install Memos](apps.md) on `homelab`. Give it a [route](routes.md) at `notes.local` and a backup target. Write a note. |
| 0:24 | [Check the backup](backup.md#3-check-that-a-backup-works), then [move the stack](move.md) to `studio`. Open the same address to find the note. |
| 0:40 | Review a [manifest](deploy.md#start-from-a-manifest) for a recipe site. Leave out `node` to see [which server Firekeeper picks](manifest.md#automatic-choice-of-the-node), then deploy the site. |
| 0:57 | Visit the [idle site](manifest.md#idle-workloads) and check the wake time. Review a [memory suggestion](insights.md) before moving the site. |
| 1:14 | Explore [pull request previews](deploy.md#preview-a-pull-request), [GitHub checks](deploy.md#wait-for-github) and [migrations](deploy.md#run-a-command-before-switching-versions). |
| 1:20 | [Switch to Bonfire](command-line.md#choose-the-web-ui). Watch the shrine, open the failed deployment, search its log and deploy a correction. |
| 1:47 | Compare [private access over Tailscale](remote-access.md) with [publishing an app through Cloudflare](routes.md#with-your-own-domain-through-cloudflare). Choose [alerts for each channel](messages.md). |

The shorter clips below use separate sample apps.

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
