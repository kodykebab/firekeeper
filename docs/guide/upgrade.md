# Upgrade Firekeeper

`fk upgrade` brings the controller and then each agent to the version of your `fk`. It uses your own SSH access and `sudo` on each host. Your workloads continue to run.

## From v0.5.0 to v0.6.0

Keep your recovery key available. Install the matching CLI and run `fk upgrade`. For a manual installation, update the controller first and then every agent. Older agents can show metrics without a storage inventory.

Check `fk node list` and `fk ps` against the hosts and workloads you expect. Open [Storage](storage.md) after the agents report in, then review [Recovery](backup.md#review-protection). Disk growth estimates need several days of history.

Existing volumes keep their paths. New stacks use [balanced placement](resources.md#placement-rules) by default. Review `fk diff -f stack.yaml` before applying placement changes. [Registry checks](apps.md#update) run on request.

## From v0.4.0 to v0.5.0

The upgrade keeps the images for rollback but discards the last GitHub build log of each app. If you need that log, save it **before installing the new CLI**. Use the v0.4.0 CLI while the old controller still runs. Repeat for each app with a different file name. Keep the files private.

```sh
(umask 077 && set -C && fk deploys shop/web --log > shop-web.log)
```

Check the saved file before continuing. The new [build history](deploy.md#follow-a-build) starts collecting logs with the next build.

Install the new CLI, then run `fk upgrade` as below. If you install packages by hand, update the controller before the agents. Finish upgrading the agents before enabling [build tests](deploy.md#test-each-version-before-the-build), [pull request tests](deploy.md#test-a-pull-request) or [pre-deploy commands](deploy.md#run-a-command-before-switching-versions).

## Before you start

- Install the new `firekeeper-cli` package on your computer. `fk version` shows the version that the cluster will get.
- Your computer needs access to `github.com`. The hosts need none.
- Your computer needs SSH access to each host, and your user there needs `sudo`. The host on which you run `fk` needs no SSH.
- Turn on the nodes that you want to upgrade.
- You need the role `admin` for the cluster.

## Run it

```sh
fk upgrade
```

`fk` downloads the packages of its own version and checks their [signature](security.md#releases). For packages that you built yourself, add `--packages DIRECTORY`. `fk` does not check the signature of these.

The command looks at every host first, shows the order and asks before it changes something. By default it connects to a node by its name, so `ssh NODE` must work. Set another destination when it does not:

```sh
fk upgrade --ssh attic=alex@192.168.1.20 --controller-ssh alex@192.168.1.10
```

For each host, `fk` then does this:

1. For the controller, it saves an encrypted [snapshot](restore.md) on your computer and waits until a node has the same one. It prints the name of the file.
2. It copies the package and installs it with the package manager of the host. `sudo` can ask for your password.
3. It waits up to 3 minutes until the host works with the new version. Each workload that worked before must work again.

An app behind a [route](routes.md) does not answer for a few seconds while the agent of the router starts again. Open shells and tunnels to a host end.

## When it stops

`fk upgrade` stops at the first failure and says why. The other hosts keep their version and continue to work. Fix the cause and run the same command again. It leaves out each host that is done.

A node that is off keeps its version. The command names it at the end and returns the exit code 5.

## Go back

An old controller refuses the database of a newer one. The way back is the snapshot from before the upgrade, which `fk upgrade` saved in `~/.config/firekeeper/snapshots` on your computer. You need the recovery key. Changes after the snapshot are lost, and your workloads continue to run.

Copy the snapshot to the host of the controller. Then run this there, with the [old packages](quick-start.md#1-install):

```sh
sudo systemctl stop firekeeper-controller
sudo mv /var/lib/firekeeper-controller /var/lib/firekeeper-controller.new
sudo mv /etc/firekeeper/controller.yaml /etc/firekeeper/controller.yaml.new
sudo apt install --allow-downgrades ./firekeeper-cli_*.deb ./firekeeper-controller_*.deb
sudo fk controller restore SNAPSHOT.age
sudo systemctl start firekeeper-controller
```

Then [check the nodes](restore.md#4-reconnect-the-nodes) as after a restore. A new `controller.yaml` has only the default settings, so copy your own changes from the old file.

## Limits

- `fk upgrade` needs the deb, rpm or pacman packages on each host. Upgrade a controller in a container or a single program by hand, and then run `fk upgrade` for the rest.
- It does not upgrade `fk` on other computers.
- It does not go back to an older version.
