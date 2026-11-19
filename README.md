# Network Reachability Analyzer

Distributed TCP reachability monitoring: a Go controller with an embedded React
UI and PostgreSQL, and agents that run on the networks you want to check and
connect only outbound. Observations from different locations stay separate, and
every aggregated status (UP, DOWN, PARTIAL, UNKNOWN) and incident comes with its
reasoning. AI analysis is optional and advisory.

```text
$ curl -s -b cookies localhost:8080/api/v1/endpoints | jq -c '.items[] | {host, port, state, reason}'
{"host":"example.com","port":443,"state":"UP","reason":"success quorum reached"}
$ curl -s -b cookies localhost:8080/api/v1/endpoints/fc42dd5590038e716bb9098ebfb8b851/observations | jq -c '.items[] | {region, class, latency_ms}'
{"region":"east","class":"SUCCESS","latency_ms":174.144206}
```

- Missing or stale observations are never counted as TCP failures or as recovery; with too little evidence the status is UNKNOWN.
- Agents need only outbound access, use their own credentials and cannot manage inventory. Provisioning tokens are one-use and expire after an hour.
- Operators log in with role-based sessions; every mutation needs a CSRF token. Bulk deletes are atomic and the UI asks you to type `DELETE`.
- Agents keep unsent results in a private state file across outages and restarts; result submissions are idempotent.
- AI output is schema-validated and redacted, cannot change monitoring facts or run anything, and has usage budgets. Monitoring and alerts work without it.

## Install

Requires Docker with Compose, Python 3 and a running Docker daemon.

```sh
git clone https://github.com/kmpoltorak/network-reachability-analyzer.git
cd network-reachability-analyzer
```

## Quick start

```sh
python3 scripts/compose.py start
```

The helper builds the images, starts PostgreSQL and the controller, and
provisions two sample agents through the API. Without a `.env` it generates one
(mode 0600, git-ignored) with credentials; it never prints secrets and creates
no targets. Open http://127.0.0.1:8080, log in as `admin` with
`NRA_ADMIN_PASSWORD` from `.env`, and add authorized endpoints under
**Endpoints**.

```sh
docker compose --profile local-db --profile agents ps
docker compose --profile local-db --profile agents logs -f controller agent-west agent-east
docker compose --profile local-db --profile agents down    # --volumes deletes all data
```

`compose.yaml` fixes the project name, so a second checkout on the same machine
reuses the same containers and volumes; set `COMPOSE_PROJECT_NAME` to keep them
apart. Back up the PostgreSQL and agent identity volumes
([backup and restore](docs/backup-restore.md)).

## Configuration

`.env` (template: `.env.example`); shell values override it.

| Variable | Meaning |
|---|---|
| `NRA_DATABASE_URL` | PostgreSQL URL; required. The default points at the local `postgres` container |
| `POSTGRES_PASSWORD` | only for the local container; must match the password in the URL |
| `NRA_ADMIN_USER`, `NRA_ADMIN_PASSWORD` | initial administrator (12–72 bytes); only creates the account if it does not exist |
| `NRA_PORT` | host port, published on `127.0.0.1` (default `8080`) |
| `NRA_METRICS_TOKEN` | bearer token for `/metrics`, at least 32 bytes |
| `NRA_LLM_API_KEY` | optional, for AI analysis |
| `NRA_NOTIFY_*` | notification secrets referenced by destinations (`url_env`, `secret_env`) |
| `NRA_SECURE_COOKIES` | `false` only for HTTP on localhost |

Every controller setting in [configs/controller.yaml](configs/controller.yaml)
can be overridden with `NRA_` plus its name (e.g. `NRA_LISTEN`, `NRA_TLS_CERT`,
`NRA_LLM_PROVIDER`). Administrators can also edit settings under **Settings**;
they apply after a restart and environment values win.

For a remote database use verified TLS, for example
`postgres://nra:URL_ENCODED_PASSWORD@db.example.net:5432/nra?sslmode=verify-full&sslrootcert=system`.
The account must be able to run migrations. To run only the controller against
it: `docker compose up -d --build controller`.

Before exposing the controller beyond localhost, put a trusted HTTPS reverse
proxy in front of it or set `tls_cert` and `tls_key`.

### Agents

Under **Agents → Provision agent** set the name, region, network failure domain,
labels and capacity. On the remote host, put the one-use token in
`NRA_PROVISION_TOKEN` and run `bin/agent -config agent.yaml` (template:
[configs/agent.yaml](configs/agent.yaml)). Preserve the agent's state file. As a
systemd service:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/nra-agent-linux-amd64 ./cmd/agent
sudo sh scripts/install-agent.sh ./bin/nra-agent-linux-amd64 --no-start
sudoedit /etc/nra-agent/agent.yaml && sudoedit /etc/nra-agent/agent.env
sudo systemctl start nra-agent
```

ARM64, updates, credential rotation and uninstall: [docs/linux-agent.md](docs/linux-agent.md).

### Monitoring

The default policy is sharded: one agent, a 10-minute interval and a 5-second
DNS-plus-connect deadline. Replicated policies compare independent agents; a
fresh quorum that disagrees gives PARTIAL
([freshness and quorum rules](docs/architecture.md#freshness-and-quorum)).
Changing an endpoint's host or port resets it to UNKNOWN until new checks finish.

Imports take `host:port` lines (`example.com:443`, `[2001:db8::1]:443`), CSV
with `host,port[,name]`, [YAML](configs/endpoints.yaml), or separate
[hosts](configs/hosts.txt) and [ports](configs/ports.txt) lists (the Cartesian
product needs confirmation). Preview validates and deduplicates; an import with
errors is rejected. Limit: 10,000 rows and 1 MiB.

Incidents are classified as possible endpoint, location, agent or
shared-network failures, with supporting and contradicting observations.
Notifications go to webhooks, Slack, SMTP (STARTTLS required) or Telegram,
routed by severity, classification, labels, group and region, with cooldowns,
maintenance windows and escalation ([notifications](docs/operations.md#notifications)).

### API

[docs/openapi.json](docs/openapi.json) documents `/api/v1`. Log in at
`/api/v1/auth/login` and send the session cookie plus `X-CSRF-Token` (from the
login response) on mutations. JSON requests need
`Content-Type: application/json`. Health: `/healthz`, `/readyz`. Metrics:
`/metrics` with an operator session or `NRA_METRICS_TOKEN`.

## Limitations

- Aggregation refresh is asynchronous and bounded, so large inventories can delay stale-state updates.
- Location independence is only as good as where agents are placed and how they are labelled; the two sample agents share one host.
- Notifications are at-least-once: a worker crash after remote acceptance can repeat one.
- Shared-network evidence is sampled, and classifications are hypotheses.
- Deleting a resolved incident removes its timeline, AI analyses and delivery records; requests already being sent cannot be recalled.
- Default retention is 30 days for transitions and resolved incidents; raw history is opt-in.
- [Benchmarks](docs/benchmarks.md) cover 10k, 50k and 100k synthetic endpoints on the controller only, not real-network or agent capacity.

## Development

Go 1.27.2+, Node 20.19+ or 22.12+, pnpm 10.34.7 and PostgreSQL 17.

```sh
make build    # frontend (embedded into the controller), then bin/controller, bin/agent, bin/loadgen
make test     # go test -race and the frontend tests
make check    # go vet, govulncheck, frontend format check
make format
export NRA_TEST_DATABASE_URL='postgres://localhost/nra_test?sslmode=disable'
(cd web && corepack pnpm exec playwright install chromium && corepack pnpm test:browser)
```

Build the frontend before the Go tests, which embed it. Without
`NRA_TEST_DATABASE_URL` the PostgreSQL and end-to-end tests skip; with it they
create and drop private schemas, so use a dedicated database. TCP tests use
local listeners, and no test calls a paid model or a real notification service.
Browser tests drive Chromium against a real controller and agent on desktop and
mobile viewports. CI also runs the full Compose deployment and drops SYN packets
in a private network namespace to check the real connection deadline. A
[runtime drill](docs/runtime-validation.md) covers two controllers, process loss
and restore. CI artifacts expire after three days.
To run the controller natively, set `NRA_DATABASE_URL` and
`NRA_ADMIN_PASSWORD`, then `NRA_SECURE_COOKIES=false bin/controller -config configs/controller.yaml`.

Built with an AI coding assistant. I wrote the spec and reviewed every change.

## License

MIT, see [LICENSE](LICENSE).
