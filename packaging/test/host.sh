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

install() {
	if command -v apt-get >/dev/null; then
		sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq /packages/*.deb >/dev/null
	else
		sudo dnf install -y -q /packages/*.rpm >/dev/null
	fi
	sudo fk init --recovery-recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p
	sudo systemctl enable -q --now firekeeper-controller
	sudo firekeeper-agent-setup podman
	wait_for "the controller answers" "fk status"
	sudo -u firekeeper firekeeper-agent enroll "$(fk node invite homelab | grep -o 'fk1-.*')"
	fk node approve homelab "$(fk node list | grep -oE '[A-Z0-9]{5}(-[A-Z0-9]{5}){3}')"
	sudo systemctl enable -q --now firekeeper-agent
	wait_for "the node is online" "fk node list | grep online"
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
			  writer:
			    container:
			      image: docker.io/library/busybox:1.37
			      memory: 32Mi
			      command: [sh, -c, "trap 'exit 0' TERM; while :; do date >> /data/log; echo tick; sleep 1; done"]
			      env: { KEY: { secret: demo-key } }
			      mounts: [{ volume: notes, path: /data }]
			    depends_on: { web: healthy }
		EOF
	} >demo.yaml
	fk apply -f demo.yaml --yes --wait
}

check() {
	wait_for "both workloads run" "[ \$(fk status | grep -c 'demo/.* running') = 2 ]"
	wait_for "the page of web" "curl -sf localhost:8080 | grep nginx"
	wait_for "the writer writes to its volume" "a=\$(sudo wc -l </srv/data/notes/log); sleep 2; [ \$(sudo wc -l </srv/data/notes/log) -gt \$a ]"
	wait_for "logs" "fk logs demo/writer | grep tick"
	fk forward demo/web 9090:80 >/dev/null &
	wait_for "a tunnel to web" "curl -sf localhost:9090 | grep nginx"
	kill %1
	wait_for "metrics with disk writes" "fk top | grep demo/writer | grep 'iB'"
}

discover() {
	podman run -d --name old -e PASS=canary docker.io/library/busybox:1.37 sleep 9999 >/dev/null
	wait_for "the existing container is found" "fk discover | grep old"
}

"$@"
