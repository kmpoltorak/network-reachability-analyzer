# Network Reachability Analyzer

Distributed TCP reachability monitoring with a Go controller, outbound-only Go
agents, PostgreSQL, and an embedded React interface.

Implementation is in progress. The controller, agents and React frontend build.
PostgreSQL/HTTP integration tests exercise monitoring, authentication, quorum,
lease fencing, incident creation, notification deduplication and AI failure handling.
See [docs/PROGRESS.md](docs/PROGRESS.md) for outstanding work and verification.
`prompt.md` is the requested specification, not a list of implemented features.

## Current development setup

Requirements: Go 1.26 or later, Node 20.19 or later, pnpm 10.34.7, PostgreSQL 17.

```sh
cd web
corepack pnpm install --frozen-lockfile
corepack pnpm build
cd ..
go build -o bin/controller ./cmd/controller
go build -o bin/agent ./cmd/agent
```

Set `NRA_DATABASE_URL` to your PostgreSQL connection URL and
`NRA_ADMIN_PASSWORD` to a generated 12–72 byte password, then run
`bin/controller`. The initial username is `admin`. Password changes in the
environment do not reset an existing account.

The default listener is `127.0.0.1:8080`. Secure session cookies require HTTPS;
configure `tls_cert` and `tls_key`, or terminate TLS at a trusted reverse proxy.
For localhost development only, set `NRA_SECURE_COOKIES=false`.

Build the frontend before Go: its assets are embedded into the controller.
Vite development mode proxies the API to `127.0.0.1:8080`.

```sh
# A dedicated test database is recommended; tests create and drop private schemas.
export NRA_TEST_DATABASE_URL='postgres://localhost/nra_test?sslmode=disable'
go test -race ./...
go vet ./...
cd web
corepack pnpm test
corepack pnpm build
```

Without `NRA_TEST_DATABASE_URL`, PostgreSQL and end-to-end HTTP tests explicitly
skip. No paid model calls or external notification accounts are used in tests.

## Implemented paths

- Session authentication with CSRF checks and admin/operator/viewer roles.
- Endpoint CRUD, bulk enable/disable/delete, imports with validation previews.
- Groups and sharded/replicated monitoring policies with agent label selectors.
- One-use agent provisioning, private identity/result files, token rotation.
- Bounded TCP checks, task leases and idempotent result processing.
- Freshness/quorum aggregation and deterministic endpoint/location/agent/shared-network incidents.
- Incident notes, acknowledgement, resolution, reopening and evidence timelines.
- Optional compatible-API/Ollama analysis queues, redaction and daily reservations.
- Alert rules, maintenance, escalation, durable delivery and recovery notifications.
- Webhook, Slack, Telegram and STARTTLS SMTP adapter implementations.
- Dashboard, management forms, Prometheus metrics and health/readiness endpoints.

SMTP, container deployment, large-inventory capacity and Linux installation have
not yet been validated. Do not treat this checkpoint as a production release.

## Development

Work takes place on feature branches. Behavior changes require tests, including
a sabotage check proving that the test detects a broken implementation. Before
opening a PR, review the diff for unnecessary complexity using `ponytail-review`.

No benchmark or deployment results have been recorded yet. Docker/Podman and
Linux systemd installation instructions will be added in the next stages.
