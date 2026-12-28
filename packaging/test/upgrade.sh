#!/bin/sh
# Upgrades a cluster of two disposable hosts from the packages of one directory to those of another one.
# It needs Docker with privileged containers. Usage: upgrade.sh debian|fedora OLD_DIRECTORY NEW_DIRECTORY
set -eu
cd "$(dirname "$0")/../.."
architecture=$(docker version --format '{{.Server.Arch}}')
distribution=$1
case $distribution in debian) kind=deb ;; *) kind=rpm ;; esac
network=firekeeper-upgrade-$distribution
docker build -q -t firekeeper-test-$distribution -f "packaging/test/$distribution.Dockerfile" packaging/test >/dev/null
remove() {
	docker rm -f -v "$network-homelab" "$network-attic" >/dev/null 2>&1 || true
	docker network rm "$network" >/dev/null 2>&1 || true
}
remove
trap remove EXIT
packages=$PWD/.tmp/packages/$network
rm -rf "$packages"
mkdir -p "$packages/old" "$packages/new"
cp "$2"/*_linux_"$architecture.$kind" "$packages/old"
cp "$3"/*_linux_"$architecture.$kind" "$packages/new"
new=$(basename "$packages"/new/firekeeper-agent_*)
new=${new#firekeeper-agent_}
new=${new%_linux_*}

docker network create "$network" >/dev/null
on() { host=$1; shift; docker exec -u alex "$network-$host" bash /host.sh "$@"; }
for host in homelab attic; do
	docker run -d --name "$network-$host" --hostname $host --network "$network" --privileged --cgroupns=private \
		--tmpfs /run --tmpfs /tmp -v "$packages/old":/packages:ro -v "$packages/new":/new:ro -v "$PWD/packaging/test/host.sh":/host.sh:ro \
		-v /var/lib/firekeeper firekeeper-test-$distribution >/dev/null
done
for host in homelab attic; do
	tries=0
	until docker exec "$network-$host" systemctl is-system-running 2>/dev/null | grep -qE 'running|degraded'; do
		tries=$((tries + 1))
		[ $tries -lt 60 ] || { echo "FAILED: $host does not start" >&2; exit 1; }
		sleep 1
	done
done

# alex has SSH access from homelab to attic. Homelab itself needs none.
address=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$network-attic")
docker exec -u alex "$network-homelab" sh -c 'umask 077; mkdir -p ~/.ssh; ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/id_ed25519
	printf "Host attic\n\tHostName %s\n\tStrictHostKeyChecking accept-new\n" "$1" >~/.ssh/config' sh "$address"
docker exec -u alex "$network-homelab" cat /home/alex/.ssh/id_ed25519.pub |
	docker exec -i -u alex "$network-attic" sh -c 'umask 077; mkdir -p ~/.ssh; cat >~/.ssh/authorized_keys'

on homelab install
token=$(docker exec -u alex "$network-homelab" fk node invite attic --without-approval | grep -o 'fk1-.*')
on attic join "$token"
on homelab cluster
on homelab upgrade "$new"
echo "PASS"
