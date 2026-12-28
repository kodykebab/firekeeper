#!/bin/bash
# Runs as a normal user on the test host and follows the quick start.
set -euo pipefail
cd

wait_for() {
	for _ in $(seq 40); do
		if eval "$2" >/dev/null 2>&1; then echo "ok: $1"; return; fi
		sleep 1
	done
	echo "FAILED: $1" >&2
	fk status >&2 || true
	sudo journalctl -u firekeeper-agent -n 20 --no-pager >&2
	exit 1
}

podman() { (cd / && sudo -u firekeeper XDG_RUNTIME_DIR="/run/user/$(id -u firekeeper)" podman "$@"); }

# address returns the address of this host in the network of Docker.
address() { getent ahostsv4 homelab | awk 'NR == 1 { print $1 }'; }

install() {
	if command -v apt-get >/dev/null; then
		sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq /packages/*.deb >/dev/null
	else
		sudo dnf install -y -q /packages/*.rpm >/dev/null
	fi
	if sudo fk init --recovery-recipient wrong 2>/dev/null || [ ! -O .config/firekeeper ]; then
		echo "FAILED: a wrong recovery key" >&2
		exit 1
	fi
	age-keygen 2>/dev/null >recovery.key
	sudo fk init --recovery-recipient "$(age-keygen -y recovery.key)"
	sudo systemctl enable -q --now firekeeper-controller
	sudo firekeeper-agent-setup podman
	wait_for "the controller answers" "fk status"
	sudo -u firekeeper firekeeper-agent enroll "$(fk node invite homelab | grep -o 'fk1-.*')"
	fk node approve homelab "$(fk node list | grep -oE '[A-Z0-9]{5}(-[A-Z0-9]{5}){3}')"
	sudo systemctl enable -q --now firekeeper-agent
	wait_for "the node is online" "fk node list | grep online"
	for wrong in "" 192.168.1 192.168.1.256 192.168.1.20:0 192.168.1.20:70000 homelab; do
		if sudo firekeeper-agent-setup router "$wrong" 2>/dev/null || sudo grep -q router /etc/firekeeper/agent.yaml; then
			echo "FAILED: the wrong router address '$wrong'" >&2
			exit 1
		fi
	done
	sudo firekeeper-agent-setup router "$(address)"
	sudo firekeeper-agent-setup router "$(address)" >/dev/null
	wait_for "the router answers on port 80" "curl -s $(address) | grep 'Nothing here'"
}

# disk mounts a filesystem for the volume at each boot. A container has no udev for its link.
disk() {
	sudo truncate -s 1G /disk.img
	sudo mkfs.ext4 -q /disk.img
	sudo mkdir -p /srv/data
	echo "/disk.img /srv/data ext4 loop 0 0" | sudo tee -a /etc/fstab >/dev/null
	sudo tee /etc/systemd/system/disk-link.service >/dev/null <<-EOF
		[Unit]
		After=srv-data.mount
		Before=firekeeper-agent.service
		[Service]
		Type=oneshot
		ExecStart=/bin/sh -c 'mkdir -p /dev/disk/by-uuid; ln -sf \$\$(findmnt -no SOURCE /srv/data) /dev/disk/by-uuid/$(sudo blkid -s UUID -o value /disk.img)'
		[Install]
		WantedBy=multi-user.target
	EOF
	sudo systemctl daemon-reload
	sudo systemctl enable -q disk-link
	sudo systemctl start srv-data.mount disk-link
	sudo firekeeper-agent volume create /srv/data/notes >volume.yaml
	sudo chown firekeeper: /srv/data/notes
}

stack() {
	printf canary | fk secret set demo-key
	{
		printf 'apiVersion: firekeeper/v1\nkind: Stack\nname: demo\nnode: homelab\n'
		cat volume.yaml
		cat <<-'EOF'
			workloads:
			  web:
			    container: { image: docker.io/library/nginx:1.29-alpine, memory: 64Mi, ports: [{ container: 80, host: 8080 }] }
			    health: { http: { port: 80, path: / } }
			    route: { host: web.local, port: 80 }
			  writer:
			    container:
			      image: docker.io/library/busybox:1.37
			      memory: 32Mi
			      command: [sh, -c, "trap 'exit 0' TERM; while :; do date >> /data/log; echo tick; sleep 1; done"]
			      env: { KEY: { secret: demo-key } }
			      mounts: [{ volume: notes, path: /data }]
			    depends_on: { web: healthy }
			  sleeper:
			    container:
			      image: docker.io/library/busybox:1.37
			      memory: 32Mi
			      command: [sh, -c, "trap 'echo stopped >> /data/sleeper; exit 0' TERM; while :; do sleep 1; done"]
			      mounts: [{ volume: notes, path: /data }]
			    idle: { freeze_after: 10s }
		EOF
	} >demo.yaml
	fk apply -f demo.yaml --yes --wait
}

check() {
	wait_for "both workloads run" "[ \$(fk status | grep -cE 'demo/(web|writer).* running') = 2 ]"
	wait_for "the idle workload sleeps" "fk status | grep 'demo/sleeper.* asleep'"
	wait_for "the page of web" "curl -sf localhost:8080 | grep nginx"
	wait_for "the route to web" "curl -sf -H 'Host: web.local' $(address) | grep nginx"
	wait_for "the block of the local network for web" "podman exec \$(podman ps -qf name=demo.web) ip route | grep 'prohibit 192.168.0.0/16'"
	wait_for "the writer writes to its volume" "a=\$(sudo wc -l </srv/data/notes/log); sleep 2; [ \$(sudo wc -l </srv/data/notes/log) -gt \$a ]"
	wait_for "logs" "fk logs demo/writer | grep tick"
	fk forward demo/web 9090:80 >/dev/null &
	wait_for "a tunnel to web" "curl -sf localhost:9090 | grep nginx"
	kill %1
	wait_for "metrics with disk writes" "fk top | grep demo/writer | grep 'iB'"
}

# stopped checks that the shutdown let a frozen container end by itself.
stopped() {
	wait_for "a clean stop of the frozen container" "sudo grep stopped /srv/data/notes/sleeper"
}

discover() {
	podman run -d --name old -e PASS=canary docker.io/library/busybox:1.37 sleep 9999 >/dev/null
	wait_for "the existing container is found" "fk discover | grep old"
}

# restore loses the controller after a change that no snapshot has.
restore() {
	sudo systemctl stop firekeeper-controller
	touch marker
	# Without an old snapshot, the controller makes a new one when it starts.
	sudo mv /var/lib/firekeeper-controller/snapshots /var/old-snapshots
	sudo systemctl start firekeeper-controller
	wait_for "the node has a new snapshot" "sudo find /var/lib/firekeeper-agent/snapshots -type f -newer marker | grep ."
	fk stop demo/writer --wait
	sudo systemctl stop firekeeper-controller
	sudo mv /var/lib/firekeeper-controller /var/lost-controller
	sudo mv /etc/firekeeper/controller.yaml /var/lost-controller.yaml

	sudo firekeeper-agent snapshot export controller.age
	grep AGE-SECRET recovery.key | sudo fk controller restore controller.age
	sudo systemctl start firekeeper-controller
	wait_for "the node waits for a decision" "fk status | grep 'homelab.*RECOVERY_HOLD'"
	fk node recover homelab
	fk node recover homelab --keep agent
	wait_for "the later stop is kept" "fk status | grep 'demo/writer.* stopped'"
	fk start demo/writer --wait
}

"$@"
