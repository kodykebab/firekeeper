#!/bin/sh
set -e
[ -d /run/systemd/system ] || exit 0
systemd-sysusers
systemd-tmpfiles --create firekeeper-agent.conf 2>/dev/null || true
systemctl daemon-reload
# An upgrade restarts only a unit that already runs.
systemctl try-restart firekeeper-agent.service firekeeper-controller.service firekeeper-tunnel.path firekeeper-tunnel.service 2>/dev/null || true
