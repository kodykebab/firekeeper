#!/bin/sh
set -e
# This runs before an upgrade too: deb says "upgrade", and rpm says "1". pacman gives a version and
# calls it only for a removal. The workloads and the state directories stay.
case "${1:-}" in
	upgrade | failed-upgrade | deconfigure | 1) ;;
	*)
		rm -f /etc/polkit-1/rules.d/50-firekeeper.rules /etc/systemd/system/sleep.target.wants/firekeeper-wake@*.service
		[ ! -d /run/systemd/system ] || systemctl disable --now firekeeper-tunnel.path firekeeper-tunnel.service firekeeper-agent.service 2>/dev/null || true
		;;
esac
