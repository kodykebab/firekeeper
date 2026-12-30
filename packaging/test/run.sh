#!/bin/sh
# Installs the packages of .tmp/release on a disposable host, runs a stack and restarts the host.
# It needs Docker with privileged containers. Usage: run.sh debian|fedora
set -eu
cd "$(dirname "$0")/../.."
architecture=$(docker version --format '{{.Server.Arch}}')
distribution=$1
name=firekeeper-test-$distribution
docker build -q -t $name -f "packaging/test/$distribution.Dockerfile" packaging/test >/dev/null
docker rm -f -v $name >/dev/null 2>&1 || true
trap 'docker rm -f -v $name >/dev/null' EXIT
packages=$PWD/.tmp/packages/$distribution
mkdir -p "$packages"
rm -f "$packages"/*.deb "$packages"/*.rpm
cp .tmp/release/*_linux_"$architecture".deb .tmp/release/*_linux_"$architecture".rpm "$packages"
docker run -d --name $name --hostname homelab --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp \
	-v "$packages":/packages:ro -v "$PWD/packaging/test/host.sh":/host.sh:ro -v /var/lib/firekeeper $name >/dev/null
on_host() { docker exec -u alex $name bash /host.sh "$@"; }

tries=0
until docker exec $name systemctl is-system-running 2>/dev/null | grep -qE 'running|degraded'; do
	tries=$((tries + 1))
	[ $tries -lt 60 ] || { echo "FAILED: the test host does not start" >&2; exit 1; }
	sleep 1
done
on_host install
docker exec -u alex $name fk doctor
on_host disk
on_host stack
on_host check
on_host tunnel
on_host reroute
on_host deploy
on_host backup
on_host check
on_host discover
echo "restart of the host"
docker exec $name systemctl poweroff || true
docker wait $name >/dev/null
docker start $name >/dev/null
sleep 3
on_host stopped
on_host give_back
on_host check
on_host restore
on_host check
echo "PASS"
