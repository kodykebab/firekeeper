#!/bin/bash
# Runs as a normal user on the test host and follows the quick start.
set -euo pipefail
cd
command -v apt-get >/dev/null && kind=deb || kind=rpm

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

install_packages() {
	if [ $kind = deb ]; then
		sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --allow-downgrades "$@" >/dev/null
	else
		sudo dnf install -y -q "$@" >/dev/null
	fi
}

install() {
	install_packages /packages/*.$kind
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
			    route: { host: web.local, port: 80, public_host: web.example.com }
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
	for workload in web writer; do
		wait_for "the block of the local network for $workload" "podman exec \$(podman ps -qf name=demo.$workload) ip route | grep 'prohibit 192.168.0.0/16'"
	done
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

# reroute checks that a new public name leaves the containers alone.
reroute() {
	before=$(podman ps -q --no-trunc | sort)
	sed -i 's/web.example.com/www.example.com/' demo.yaml
	fk apply -f demo.yaml --yes --wait
	wait_for "the new name reaches the app" "sudo curl -s --unix-socket /run/firekeeper-agent/public.sock http://www.example.com | grep nginx"
	[ "$(podman ps -q --no-trunc | sort)" = "$before" ] || { echo "FAILED: a new name replaced a container" >&2; exit 1; }
	echo "ok: a new name keeps the containers"
}

# deploy creates an app in the stack from its source, without a manifest.
deploy() {
	sudo install -d -o firekeeper -g firekeeper -m 700 /srv/data/images
	echo "images: /srv/data/images" | sudo tee -a /etc/firekeeper/agent.yaml >/dev/null
	sudo systemctl restart firekeeper-agent
	mkdir app
	cat >app/Dockerfile <<-'EOF'
		FROM docker.io/library/busybox:1.37
		COPY page /www/index.html
		RUN sleep 2
		CMD ["sh", "-c", "httpd -p 8000 -h /www; trap 'exit 0' TERM; while :; do sleep 1; done"]
	EOF
	echo one >app/page
	before=$(podman ps -q --no-trunc | sort)
	wait_for "the creation of an app" "fk deploy demo/app app --memory 32Mi --port 8000 --host app.local"
	wait_for "the first version" "curl -sf -H 'Host: app.local' $(address) | grep one"
	echo two >app/page
	fk node build-limits homelab --time 1s
	if fk deploy demo/app app >slow.log 2>&1 || ! grep -q "took longer than 1s" slow.log; then
		cat slow.log >&2
		echo "FAILED: the time limit of a build" >&2
		exit 1
	fi
	fk node build-limits homelab --time 10m --memory 256Mi
	fk deploy demo/app app
	wait_for "the second version" "curl -sf -H 'Host: app.local' $(address) | grep two"
	[ "$(podman ps -q --no-trunc -f name=demo.web -f name=demo.writer -f name=demo.sleeper | sort)" = "$before" ] || { echo "FAILED: a new app replaced a container" >&2; exit 1; }
	fk export demo | grep -q /srv/data/notes || { echo "FAILED: the stack lost its volume" >&2; exit 1; }
	echo "ok: a new app changes nothing else in its stack"
}

# backup follows the guide: a target on this host, a restore in place and one into a directory.
backup() {
	before=$(sudo stat -c %U:%a /srv/data/notes)
	command=$(sudo firekeeper-agent backup-target create /srv/data/backups | tail -1 | sed 's/NAME/disk/; s/NODE/homelab/')
	$command
	sed -i 's/^node: homelab$/&\nbackup: { target: disk }/' demo.yaml
	fk apply -f demo.yaml --yes | grep Saved
	wait_for "the first backup" "fk backup | grep 'demo.* ok'"
	sudo touch /srv/data/notes/later
	fk backup restore demo latest --yes --wait
	if sudo test -e /srv/data/notes/later || [ "$(sudo stat -c %U:%a /srv/data/notes)" != "$before" ]; then
		echo "FAILED: the volume is not back" >&2
		exit 1
	fi
	fk backup now demo --wait
	fk backup discard demo --yes --wait
	sudo install -d -o firekeeper -m 700 /srv/data/restored
	fk backup restore demo latest --node homelab --directory /srv/data/restored --wait
	sudo grep -q "directory: /srv/data/restored/notes" /srv/data/restored/manifest.yaml
	sudo test -s /srv/data/restored/notes/log
	sudo sh -c 'cat /srv/data/backups/*/firekeeper-snapshot.f' | age -d -i recovery.key | wc -c | grep -vx 0
	if sudo grep -rqa -e tick -e 'kind: Stack' /srv/data/backups; then echo "FAILED: the backups are not encrypted" >&2; exit 1; fi
	podman ps -aqf name=fk-helper | grep . && { echo "FAILED: a helper is left over" >&2; exit 1; }
	echo "ok: backups"
}

# tunnel runs a program with the name cloudflared, which tries what a stranger in the Cloudflare account could try.
tunnel() {
	sudo tee /usr/local/bin/cloudflared >/dev/null <<-EOF
		#!/bin/sh
		[ "\$2" != run ] || { echo "--token-file"; exit; }
		for last; do :; done
		try() { curl -sk -o /dev/null -m 3 "\$@" && echo open || echo closed; }
		echo "token \$(cat "\$last")"
		echo "router \$(curl -s -m 3 --unix-socket /run/firekeeper-agent/public.sock http://web.local | grep -o 'Nothing here' | head -1)"
		echo "public \$(curl -s -m 3 --unix-socket /run/firekeeper-agent/public.sock http://web.example.com | grep -o nginx | head -1)"
		echo "loopback \$(try http://127.0.0.1:8080) home \$(try http://$(address)) internet \$(try https://1.1.1.1)"
		echo "resolver \$(head -1 /etc/resolv.conf)"
		echo "state \$(ls /var/lib/firekeeper-agent 2>/dev/null || echo closed)"
		exec sleep infinity
	EOF
	sudo chmod 755 /usr/local/bin/cloudflared
	sudo firekeeper-agent-setup cloudflare
	if systemctl is-active -q firekeeper-tunnel; then echo "FAILED: the tunnel runs without a token" >&2; exit 1; fi
	token=/var/lib/firekeeper-agent/tunnel-token
	journal() { sudo journalctl -u firekeeper-tunnel -o cat --no-pager; }
	save_token() { echo "$1" | sudo -u firekeeper sh -c "umask 077; cat >$token.new && mv $token.new $token"; }
	save_token first
	wait_for "the tunnel starts with the token" "journal | grep -x 'token first'"
	wait_for "the tunnel gets no private name" "journal | grep -x 'router Nothing here'"
	wait_for "the tunnel reaches the public app" "journal | grep -x 'public nginx'"
	wait_for "the tunnel cannot reach the home" "journal | grep -x 'loopback closed home closed internet open'"
	wait_for "the tunnel uses public resolvers" "journal | grep -x 'resolver nameserver 1.1.1.1'"
	wait_for "the tunnel cannot read the state of the agent" "journal | grep -x 'state closed'"
	save_token second
	wait_for "a new token restarts the tunnel" "journal | grep -x 'token second'"
	sudo rm $token
	wait_for "the tunnel stops without a token" "! systemctl is-active -q firekeeper-tunnel"
}

discover() {
	podman run -d --name old --restart always -e PASS=canary docker.io/library/busybox:1.37 sh -c "trap 'exit 0' TERM; while :; do sleep 0.2; done" >/dev/null
	wait_for "the existing container is found" "fk discover | grep old"
	id=$(podman inspect -f '{{.Id}}' old)
	fk adopt "$(fk discover | awk '$3 == "old" { print $1 }')" --yes --wait
	[ "$(podman inspect -f '{{.Id}} {{.State.Status}} {{.HostConfig.RestartPolicy.Name}}' old)" = "$id running no" ]
	fk stop old/old --wait
	[ "$(podman inspect -f '{{.State.Status}}' old)" = exited ]
	fk start old/old --wait
	echo "ok: Firekeeper controls the existing container"
}

# give_back runs after a restart of the host.
give_back() {
	wait_for "the existing container runs again after the restart" "fk status | grep 'old/old.* running'"
	started=$(podman inspect -f '{{.Id}} {{.State.StartedAt}}' old)
	fk rm old --yes --wait
	[ "$(podman inspect -f '{{.Id}} {{.State.StartedAt}} {{.State.Status}} {{.HostConfig.RestartPolicy.Name}}' old)" = "$started running always" ]
	echo "ok: the container is as it was before"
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

# join adds this host to the cluster of homelab.
join() {
	install_packages /packages/firekeeper-agent*.$kind
	sudo firekeeper-agent-setup podman
	sudo -u firekeeper firekeeper-agent enroll "$1"
	sudo systemctl enable -q --now firekeeper-agent
}

# cluster runs one workload on each of the two hosts.
cluster() {
	wait_for "both nodes are online" "[ \$(fk node list | grep -c online) = 2 ]"
	for node in attic homelab; do
		cat <<-EOF
			---
			apiVersion: firekeeper/v1
			kind: Stack
			name: on-$node
			node: $node
			workloads:
			  web:
			    container: { image: docker.io/library/busybox:1.37, memory: 32Mi, init: true, command: [sleep, "9999"] }
		EOF
	done >cluster.yaml
	fk apply -f cluster.yaml --yes --wait
}

versions() { fk node show "$1" | awk '$1 == "Agent" { print $2 }'; }
starts() { podman inspect -f '{{.Id}} {{.State.StartedAt}}' "$(podman ps -qf name=web)"; }

# upgrade runs with a broken agent on attic first, which is the first node in the order.
upgrade() {
	new=$1
	install_packages /new/firekeeper-cli*.$kind
	before=$(starts)
	if fk upgrade --packages /new --ssh homelab=attic --yes; then
		echo "FAILED: the wrong host was taken" >&2
		exit 1
	fi
	ssh attic 'sudo mkdir -p /etc/systemd/system/firekeeper-agent.service.d; printf "[Service]\nExecStart=\nExecStart=/bin/false\n" | sudo tee /etc/systemd/system/firekeeper-agent.service.d/broken.conf >/dev/null'
	if fk upgrade --packages /new --yes >upgrade.log 2>&1; then
		cat upgrade.log
		echo "FAILED: a broken agent did not stop the upgrade" >&2
		exit 1
	fi
	cat upgrade.log
	grep -q "attic: the agent did not connect" upgrade.log && grep -q "controller: works with version $new" upgrade.log
	[ "$(versions homelab)" != "$new" ] || { echo "FAILED: the upgrade did not stop at attic" >&2; exit 1; }
	ssh attic 'sudo rm /etc/systemd/system/firekeeper-agent.service.d/broken.conf; sudo systemctl daemon-reload'
	fk upgrade --packages /new --yes
	[ "$(versions homelab)" = "$new" ] && [ "$(versions attic)" = "$new" ]
	wait_for "both workloads run" "[ \$(fk ps | grep -c running) = 2 ]"
	[ "$(starts)" = "$before" ] || { echo "FAILED: the container was restarted" >&2; exit 1; }
	fk upgrade --packages /new --yes | grep "Every host"
	back
	echo "ok: the upgrade"
}

# back returns to the old controller, as the guide for upgrades shows.
back() {
	saved=$(ls "$HOME"/.config/firekeeper/snapshots/*.age)
	sudo systemctl stop firekeeper-controller
	sudo mv /var/lib/firekeeper-controller /var/lib/firekeeper-controller.new
	sudo mv /etc/firekeeper/controller.yaml /etc/firekeeper/controller.yaml.new
	install_packages /packages/firekeeper-cli*.$kind /packages/firekeeper-controller*.$kind
	grep AGE-SECRET recovery.key | sudo fk controller restore "$saved"
	sudo systemctl start firekeeper-controller
	wait_for "both nodes follow the old controller" "[ \$(fk node list | grep -c online) = 2 ]"
	wait_for "both workloads run" "[ \$(fk ps | grep -c running) = 2 ]"
	[ "$(starts)" = "$before" ] || { echo "FAILED: the container was restarted" >&2; exit 1; }
}

"$@"
