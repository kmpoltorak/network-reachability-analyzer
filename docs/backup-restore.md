# Backup and restore

PostgreSQL contains inventory, accounts, incident history, queued work and hashed
agent credentials. Each agent's state file contains its matching credential and
unsent observations. Preserve both, plus deployment configuration and environment
secrets. A database dump alone cannot reconstruct an agent's private credential.

The following commands target the repository's default Compose deployment. Run
them from its directory with Docker access. For custom deployments, stop every
controller and agent replica and use the configured database/user/state paths.
Keep backups encrypted and access-controlled, with a copy off the deployment host.
Never commit dumps, state files or environment files.

## Create a consistent backup

This procedure pauses monitoring and delivery. PostgreSQL stays running. Use the
same application revision when testing restoration; save its revision alongside
the backup. Run the commands in a shell that stops on failure:

```sh
set -eu
umask 077
backup_dir="$HOME/nra-backups/$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$backup_dir"
chmod 700 "$backup_dir"
git rev-parse HEAD > "$backup_dir/revision.txt"
cp .env "$backup_dir/controller.env"
cp -R configs "$backup_dir/configs"
cp compose.yaml "$backup_dir/compose.yaml"

docker compose --profile agents stop -t 30 agent-west agent-east controller
docker compose exec -T postgres pg_dump -U nra -d nra -Fc > "$backup_dir/database.dump"
docker compose cp agent-west:/var/lib/nra/agent-state.json "$backup_dir/west-state.json"
docker compose cp agent-east:/var/lib/nra/agent-state.json "$backup_dir/east-state.json"
chmod 600 "$backup_dir"/*.json "$backup_dir/controller.env" "$backup_dir/database.dump"
docker compose exec -T postgres pg_restore --list < "$backup_dir/database.dump" > "$backup_dir/database.contents"
docker compose --profile agents start controller agent-west agent-east
```

The archive listing checks its header/catalog, not the full restoration. A failed
command leaves workers stopped: inspect the error before restarting them. Do not
treat an incomplete backup directory as a successful backup. Include extra
environment sources, reverse-proxy/TLS configuration and remote agent state in
your site's backup procedure. Do not print their contents in logs.

## Restore without overwriting the source database

First test in a separate deployment with delivery destinations and model access
disabled, outbound network access restricted, and no agents probing production
targets. A restored database retains queued deliveries and monitoring targets;
starting its workers can send messages and make probes immediately.

For an actual recovery, stop every controller/agent and retain the current data
and state as a rollback point. Restore with the PostgreSQL 17 tools supplied by
the deployment. The example creates a new database; it deliberately fails if that
database already exists. Set `backup_dir` to the selected complete backup:

```sh
set -eu
docker compose --profile agents stop -t 30 agent-west agent-east controller
docker compose exec -T postgres createdb -U nra nra_restored
docker compose exec -T postgres pg_restore -U nra --exit-on-error --no-owner \
  -d nra_restored < "$backup_dir/database.dump"
```

Do not start workers if pg_restore exits unsuccessfully. Leave the failed restore
database for inspection and retry into another fresh database. Do not use
`--clean`, delete the original database or remove volumes to make a restore pass.

Restore the agent files while their services remain stopped. These commands write
as the image's UID 65532, preserving the volume's existing owner and mode 0600:

```sh
docker compose --profile agents run --rm --no-deps -T --entrypoint sh agent-west \
  -ec 'umask 077; cat > /var/lib/nra/agent-state.json; chmod 600 /var/lib/nra/agent-state.json' < "$backup_dir/west-state.json"
docker compose --profile agents run --rm --no-deps -T --entrypoint sh agent-east \
  -ec 'umask 077; cat > /var/lib/nra/agent-state.json; chmod 600 /var/lib/nra/agent-state.json' < "$backup_dir/east-state.json"
```

Securely restore the matching `.env`/configuration. In a private Compose override,
change the controller's `NRA_DATABASE_URL` database component from `nra` to
`nra_restored`, preserving the correct connection credentials. Pass that override
to every subsequent Compose command. The default `compose.yaml` fixes this URL,
so adding a different URL to `.env` alone does not change it. Recreate controllers
to apply the environment and start the agents with their restored files.

Use the backed-up application revision first. Verify readiness, login, inventory,
incident notes/actions and fresh agent heartbeats. Confirm the agent IDs are
unchanged, state permissions are 0600 and new checks complete on authorized
targets. Review notification delivery history for retried messages. Queued work
may repeat after recovery; remote acceptance before a crash can cause duplicate
notifications. Credential rotations after the backup require reconciliation with
the recovered database; an old state file may no longer authenticate.

For native Linux agents, stop `nra-agent`, restore
`/var/lib/nra-agent/agent-state.json` owned by `nra-agent:nra-agent` with mode 0600,
then start the service after the controller is ready. See [Linux service
permissions](linux-agent.md#permissions-and-hardening).

## Repeatable restore verification

The [isolated runtime drill](runtime-validation.md) performs a real pg_dump and
pg_restore into a new database, compares every public table, rejects an empty
archive, restores private agent files and verifies new heartbeats, stable IDs,
incident actions/notes and successful checks. Run it before changing the backup
procedure. It validates generated test data; it does not validate your site's
backup storage, encryption, remote agents or recovery time objective.
