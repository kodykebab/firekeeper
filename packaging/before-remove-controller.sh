#!/bin/sh
set -e
# deb says "remove" and rpm says "0" for a removal, which is not an upgrade. The workloads and
# the state directories stay.
case "${1:-remove}" in
	remove | 0) [ ! -d /run/systemd/system ] || systemctl disable --now "firekeeper-controller.service" 2>/dev/null || true ;;
esac
