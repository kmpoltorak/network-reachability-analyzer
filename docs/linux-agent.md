# Linux agent as a systemd service

The unit runs the agent as the dedicated `nra-agent` system user. It starts after
network-online, restarts on failure and stores identity/pending results privately
in `/var/lib/nra-agent`. It requires outbound access to the controller and targets;
no inbound firewall port is needed.

## Build and copy

Build for the remote host's architecture from the repository root:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/nra-agent-linux-amd64 ./cmd/agent
# Use GOARCH=arm64 for a 64-bit ARM host.
```

Copy that binary to the Linux host, together with this repository's `scripts`,
`configs` and `deployments/systemd` directories, or clone the repository there.
CI also attaches `linux-agents` build artifacts to successful verification runs.
These artifacts expire after three days.
Use binaries from a revision you have reviewed and tested.

## Install

Requirements: Linux, systemd, root privileges, `useradd`, `groupadd`, `getent`,
`install`, `od` and a system CA trust store. Debian/Ubuntu and compatible systems
provide these tools. The installer rejects a non-Linux binary and preserves
existing configuration and identity files.

```sh
sudo sh scripts/install-agent.sh ./bin/nra-agent-linux-amd64 --no-start
sudoedit /etc/nra-agent/agent.yaml
sudoedit /etc/nra-agent/agent.env
```

Set the YAML controller URL to your HTTPS service. Keep `allow_http: false` for
remote operation. The state path should remain
`/var/lib/nra-agent/agent-state.json`. Set concurrency/batch sizes within the
provisioned capacity. The controller's provisioned identity owns its location,
labels and maximum capacity.

In the web UI choose **Agents → Provision agent**, create the identity metadata,
and put its one-use token in the root-only environment file:

```text
NRA_PROVISION_TOKEN=<one-use token from the controller>
```

Start and inspect the service:

```sh
sudo systemctl start nra-agent
sudo systemctl status nra-agent --no-pager
sudo journalctl -u nra-agent -f
```

The installer enables boot startup. After registration succeeds, confirm the
agent is online in the UI. Remove `NRA_PROVISION_TOKEN` from `agent.env` afterward;
the private state file now supplies its stable identity. A consumed or expired
provisioning token cannot register a second agent.

## Permissions and hardening

| Path | Owner / mode | Purpose |
|---|---|---|
| /usr/local/bin/nra-agent | root:root 0755 | Binary |
| /etc/nra-agent | root:nra-agent 0750 | Configuration directory |
| /etc/nra-agent/agent.yaml | root:nra-agent 0640 | Non-secret connection settings |
| /etc/nra-agent/agent.env | root:root 0600 | First-start provisioning token |
| /var/lib/nra-agent | nra-agent:nra-agent 0700 | Persistent private state |
| agent-state.json | nra-agent:nra-agent 0600 | Credential and pending results |

The service drops capabilities, denies privilege escalation, protects the system
and home directories and restricts writable state to its systemd state directory.
It permits IPv4, IPv6 and Unix sockets for DNS/TLS/network operation. Limits are
256 MiB memory, 128 OS tasks and 4,096 file descriptors; adjust through
`sudo systemctl edit nra-agent` if measurements justify different limits.

## Update

Build/copy the next Linux binary, then rerun the installer without `--no-start`:

```sh
sudo sh scripts/install-agent.sh ./bin/nra-agent-linux-amd64
sudo journalctl -u nra-agent -n 50 --no-pager
```

The binary is replaced by rename before restarting. Existing YAML, environment
and identity files are retained. Back up the private state before an upgrade.
To roll back, rerun the installer with the previous compatible binary.

## Credential rotation

Stop the service, rotate the credential in the controller UI and replace only the
`token` value in the private JSON state file. Keep its ownership and mode 0600,
then start the service. Do not delete the identity or pending-result queue.
Disabling the agent in the controller immediately blocks its API access.

## Uninstall

```sh
sudo sh scripts/uninstall-agent.sh
```

This stops/disables the unit and removes the installed unit and binary. The
system user, configuration and state remain available for reinstall or recovery.
Remove them separately only if deliberately discarding that agent identity.

The uninstall script resets failure state only when the unit is actually failed;
an inactive or unloaded unit does not require that operation.
