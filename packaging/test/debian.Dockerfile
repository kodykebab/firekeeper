# A disposable host with systemd and rootless Podman.
FROM debian:trixie
RUN apt-get update -qq \
	&& DEBIAN_FRONTEND=noninteractive apt-get install -y -qq systemd systemd-container dbus-user-session libpam-systemd polkitd \
		podman uidmap passt iptables sudo curl age e2fsprogs openssh-server >/dev/null \
	&& useradd --create-home --shell /bin/bash alex \
	&& echo 'alex ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/alex \
	&& printf '[network]\nfirewall_driver="iptables"\n' >/etc/containers/containers.conf
# A real host shares its mounts, so that Podman sees a disk that comes later.
CMD ["/bin/sh", "-c", "mount --make-rshared / && exec /sbin/init"]
