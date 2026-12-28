# A disposable host with systemd and rootless Podman.
FROM fedora:43
RUN dnf install -y -q systemd systemd-container dbus-daemon polkit podman passt iptables-nft sudo curl age e2fsprogs util-linux openssh-server openssh-clients >/dev/null \
	&& rpm --setcaps shadow-utils \
	&& useradd --create-home --shell /bin/bash alex \
	&& echo 'alex ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/alex \
	&& printf '[network]\nfirewall_driver="iptables"\n' >/etc/containers/containers.conf
# A real host shares its mounts, so that Podman sees a disk that comes later.
CMD ["/bin/sh", "-c", "mount --make-rshared / && exec /sbin/init"]
