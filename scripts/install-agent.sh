#!/bin/sh
# Install an already-built Linux binary; never download or replace credentials.
set -eu

usage() {
    echo "Usage: sudo sh scripts/install-agent.sh /path/to/nra-agent [--no-start]" >&2
    exit 2
}

if [ "$(id -u)" -ne 0 ]; then
    echo "Run the installer as root." >&2
    exit 1
fi
if [ "$(uname -s)" != Linux ]; then
    echo "This installer requires Linux with systemd." >&2
    exit 1
fi
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    usage
fi
binary=$1
start=yes
if [ "$#" -eq 2 ]; then
    if [ "$2" != --no-start ]; then usage; fi
    start=no
fi
if [ ! -f "$binary" ] || [ ! -x "$binary" ]; then
    echo "The agent binary must be an executable regular file." >&2
    exit 1
fi
magic=$(od -An -tx1 -N4 "$binary" | tr -d ' \n')
if [ "$magic" != 7f454c46 ]; then
    echo "Expected a Linux ELF binary. Build with GOOS=linux." >&2
    exit 1
fi

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
command -v systemctl >/dev/null
command -v useradd >/dev/null
command -v groupadd >/dev/null

if ! getent group nra-agent >/dev/null; then
    groupadd --system nra-agent
fi
if ! id nra-agent >/dev/null 2>&1; then
    useradd --system --gid nra-agent --home-dir /var/lib/nra-agent --no-create-home \
        --shell /usr/sbin/nologin nra-agent
fi
agent_uid=$(id -u nra-agent)
if [ "$agent_uid" -eq 0 ] || [ "$agent_uid" -ge 1000 ]; then
    echo "Existing nra-agent must be a dedicated non-root system account." >&2
    exit 1
fi

install -d -o root -g nra-agent -m 0750 /etc/nra-agent
install -d -o nra-agent -g nra-agent -m 0700 /var/lib/nra-agent
if [ -L /etc/nra-agent/agent.yaml ] || [ -L /etc/nra-agent/agent.env ]; then
    echo "Refusing to use symlinked service configuration." >&2
    exit 1
fi
if [ ! -e /etc/nra-agent/agent.yaml ]; then
    install -o root -g nra-agent -m 0640 "$root/configs/agent.yaml" /etc/nra-agent/agent.yaml
fi
if [ ! -e /etc/nra-agent/agent.env ]; then
    umask 077
    printf '%s\n' '# Supply a one-use token from the controller for the first start.' \
        'NRA_PROVISION_TOKEN=' > /etc/nra-agent/agent.env
    chmod 0600 /etc/nra-agent/agent.env
fi

# Rename leaves a running process on its old inode until systemd restarts it.
trap 'rm -f /usr/local/bin/.nra-agent.new' EXIT
trap 'exit 1' HUP INT TERM
install -o root -g root -m 0755 "$binary" /usr/local/bin/.nra-agent.new
mv -f /usr/local/bin/.nra-agent.new /usr/local/bin/nra-agent
install -o root -g root -m 0644 "$root/deployments/systemd/nra-agent.service" \
    /etc/systemd/system/nra-agent.service
systemctl daemon-reload
systemctl enable nra-agent.service
if [ "$start" = yes ]; then
    systemctl restart nra-agent.service
    systemctl is-active --quiet nra-agent.service
fi
echo "Installed nra-agent. Configuration and existing identity were preserved."
echo "Configure /etc/nra-agent/agent.yaml and agent.env before the first start."
