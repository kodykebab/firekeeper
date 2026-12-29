# VMs

Firekeeper creates VMs from cloud images, and it can also start and stop a VM that you have already. Both need libvirt on the node, and `libvirt` as the second word of the setup, such as `sudo firekeeper-agent-setup docker libvirt`.

## Create a VM

```yaml
apiVersion: firekeeper/v1
kind: Stack
name: lab
node: homelab
workloads:
  devbox:
    vm:
      image: debian-13
      memory: 2Gi
      cpus: 2
      disk: 20Gi
      keys: ["ssh-ed25519 AAAA… me@laptop"]
    ssh: { user: me }
```

```sh
fk apply -f lab.yaml
fk ssh lab/devbox
```

The node downloads the image, makes a disk from it and starts the VM. The VM creates the user of `ssh.user`, who can log in only with one of the `keys` and can use `sudo` without a password.

| Key | Default | Meaning |
| --- | --- | --- |
| `image` | Required | `arch`, `debian-13`, `ubuntu-24.04`, `ubuntu-26.04`, or the URL of a cloud image in the format qcow2 for x86-64. The image needs cloud-init. |
| `sha256` | None | The checksum of the image. A URL without TLS needs it. |
| `memory` | Required | The memory of the VM. It counts fully against the memory of the node. |
| `cpus` | `1` | The number of processors |
| `disk` | Required | The largest size of the disk. The file grows with its content. |
| `network` | `default` | A libvirt network of the node. It must be active: `sudo virsh net-autostart default && sudo virsh net-start default` |
| `keys` | Required | The public SSH keys of the first user |

## Change a VM

A new value for `memory`, `cpus`, `disk` or `network` restarts the VM. The plan says so before you agree.

- The disk can grow, but it cannot become smaller. Cloud images enlarge their filesystem at the next boot.
- The image stays. For another image, create a VM with another name.
- The VM reads `ssh.user` and `keys` only at its first start. Change them inside the VM too.
- Firekeeper does not update the system inside the VM.

## Remove a VM

`fk rm` shuts the VM down and deletes it, but its disk stays. A new VM with the same names and the same image gets this disk back. To delete the disk and its data, run this on the node:

```sh
sudo virsh vol-list firekeeper
sudo virsh vol-delete lab.devbox.qcow2 --pool firekeeper
```

If the disk of a VM is gone, Firekeeper reports an error. It never replaces the disk with an empty one.

## VMs with the same image

VMs of a node with the same `image` and `sha256` share one download. The disk of each VM holds only what differs from it, so a second VM starts at once and needs little space.

The shared image has a name such as `base-0123456789abcdef.qcow2` in the same storage pool. **Never change or delete it yourself**, because every disk that was made from it is then lost. Firekeeper keeps it as long as a disk in the pool needs it, also the disk of a removed VM. It deletes an image that no disk needs when the agent starts, or before it downloads another one. The next VM then gets the newest version of the image.

To take a disk out of the pool, make a complete copy:

```sh
sudo qemu-img convert -O qcow2 /var/lib/libvirt/images/firekeeper/lab.devbox.qcow2 devbox.qcow2
```

A VM from an earlier version of Firekeeper keeps its complete disk.

## The place of the disks

The disks are in the libvirt storage pool `firekeeper`, which the agent creates in `/var/lib/libvirt/images/firekeeper`. For another place, define a pool with this name before the first VM:

```sh
sudo virsh pool-define-as firekeeper dir --target /srv/vms
sudo virsh pool-autostart firekeeper
sudo virsh pool-start firekeeper --build
```

## Use an existing VM

`vm: { domain: UUID }` binds an existing libvirt VM. `virsh domuuid NAME` prints the UUID. Firekeeper starts and stops the VM. It never changes or deletes it.

An existing VM is blocked until all of these are true:

- It is persistent and has no managed-save state.
- Its autostart is off.
- It does not restart by itself after a crash or a power-off.
- libvirt can open each of its disks.
- Each disk file outside the root filesystem has a volume in the manifest.

## Limits

[Backups](backup.md) leave out VMs, and a VM cannot [move](move.md) to another node.
