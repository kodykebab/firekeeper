# Web walkthroughs

[Watch the v0.6.0 launch film](../media/firekeeper-launch.mp4) for a one-minute overview of app placement, storage, backups and remote access. The film includes music.

<video controls playsinline preload="metadata" width="100%" aria-label="Firekeeper v0.6.0 launch film" src="../media/firekeeper-launch.mp4"></video>

## Carbon tour

[Take the two-minute tour](../media/firekeeper-tour.mp4) to follow Trailbook, a trail journal running on rootless Podman. The tour uses Firekeeper v0.6.0 with the IBM Carbon interface and silent, on-screen instructions.

<video controls playsinline preload="metadata" width="100%" aria-label="Trailbook in Firekeeper Carbon" src="../media/firekeeper-tour.mp4"></video>

| Time | Follow along |
| --- | --- |
| 0:04 | Open Carbon with `fk ui` and check which hosts are online. |
| 0:10 | [Browse the catalog](apps.md#browse-the-built-in-catalog) or start from a [manifest](manifest.md) like Trailbook. |
| 0:16 | [Compare hosts](resources.md#compare-hosts) and see how a preferred label and [fast storage](storage.md#choose-storage-for-a-stack) affect placement. |
| 0:22 | Find the journal volume and its [backup target](storage.md#check-protection). |
| 0:28 | [Search for the stack](command-line.md#navigate-the-cluster). Open [Topology](topology.md) and trace the links to its host, container, volume and backup. |
| 0:40 | [Run a backup drill](backup.md#review-protection) in isolation, then [plan for a lost host](backup.md#move-an-app-after-the-loss-of-a-host). |
| 0:53 | Review the new image and [schedule an update](apps.md#schedule-a-maintenance-window). Firekeeper backs up the journal before switching versions. |
| 1:11 | [Move the stack](move.md) and its volume to a second host. |
| 1:17 | [Evacuate that host for maintenance](maintenance.md#evacuate-and-return-a-node). Preview the move to a third host, approve it and check the maintenance hold. |
| 1:35 | Open the journal on the third host and compare its contents with the original. |
| 1:52 | Open [Recovery](backup.md#review-protection) to verify that the latest backup passed its drill. |

## Run your first app

[View the running stack](../media/running.png) · [Watch Carbon (MP4)](../media/first-app.mp4) · [Open the GIF](../media/first-app.gif)

1. Start with an approved online node named `homelab` and port 8080 free. If setup already installed `hello`, skip to step 4.
2. In **New app**, choose **a manifest**. Paste the [hello manifest](quick-start.md#4-run-a-stack).
3. Select **Show plan**. Expect one new workload named `web`. Select **Apply this plan**.
4. Open **Overview** and wait for `hello` to show **Running**. Run `curl http://localhost:8080` on the host. Expect the nginx welcome page.
5. When finished, run `fk rm hello` and confirm removal.

## Investigate a failed build

1. Open **Overview** and follow **Review deployment** for the affected app. The example uses a disposable shop whose Dockerfile contains a failing `RUN false` step.
2. Compare **Failed** with **Current version**. Choose **Show log** beside the failed attempt.
3. Search for `false` to isolate the failing command. Correct the source before deploying again.
4. Request the shop page. The first version still responds because the replacement failed during the build. A [failed health check](concepts.md#understand-an-update) has different consequences.
