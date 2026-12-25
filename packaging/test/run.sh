#!/bin/sh
# Installs the packages of .tmp/release on a disposable host, runs a stack and restarts the host.
# It needs Docker with privileged containers.
set -eu
cd "$(dirname "$0")/../.."
architecture=$(docker version --format '{{.Server.Arch}}')
name=firekeeper-test-install
docker build -q -t $name packaging/test >/dev/null
docker rm -f -v $name >/dev/null 2>&1 || true
trap 'docker rm -f -v $name >/dev/null' EXIT
packages=$PWD/.tmp/packages
mkdir -p "$packages"
rm -f "$packages"/*.deb
cp .tmp/release/*_linux_"$architecture".deb "$packages"
docker run -d --name $name --hostname homelab --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp \
	-v "$packages":/packages:ro -v "$PWD/packaging/test/host.sh":/host.sh:ro -v /var/lib/firekeeper $name >/dev/null
on_host() { docker exec -u alex $name bash /host.sh "$@"; }

until docker exec $name systemctl is-system-running >/dev/null 2>&1; do sleep 1; done
on_host install
on_host disk
on_host stack
on_host check
on_host discover
echo "restart of the host"
docker exec $name systemctl poweroff || true
docker wait $name >/dev/null
docker start $name >/dev/null
sleep 3
on_host check
echo "PASS"
