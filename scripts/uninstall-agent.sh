#!/bin/sh
# Preserve identity and configuration unless the operator separately removes them.
set -eu

if [ "$(id -u)" -ne 0 ] || [ "$(uname -s)" != Linux ]; then
    echo "Run this script as root on Linux with systemd." >&2
    exit 1
fi
if systemctl cat nra-agent.service >/dev/null 2>&1; then
    if systemctl is-failed --quiet nra-agent.service; then
        systemctl reset-failed nra-agent.service
    fi
    systemctl disable --now nra-agent.service
fi
rm -f /etc/systemd/system/nra-agent.service /usr/local/bin/nra-agent
systemctl daemon-reload
echo "Service and binary removed. Configuration, identity and system account retained."
