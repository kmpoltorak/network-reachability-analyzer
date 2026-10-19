# Network Reachability Analyzer

Distributed TCP monitoring with a Go controller, outbound-only agents, PostgreSQL
and an embedded React management interface. Observations from different locations
remain separate; every aggregated status includes its reasoning.

```mermaid
flowchart LR
  Browser[Operator browser] -->|HTTPS: UI and API| Controller[Go controller + embedded React]
  West[Agent: network west] -->|Outbound HTTPS| Controller
  East[Agent: network east] -->|Outbound HTTPS| Controller
  West -->|TCP checks| Targets[Authorized endpoints]
  East -->|TCP checks| Targets
  Controller --> DB[(PostgreSQL)]
  Controller --> Notifications[Webhook / Slack / SMTP / Telegram]
  Controller -. Optional advisory analysis .-> LLM[Compatible API / Ollama]
```

## Capabilities

- IPv4, IPv6 and DNS targets, groups, labels, policies and import previews.
- Sharded and replicated monitoring, bounded TCP workers and overall deadlines.
- Task leases, idempotent results and UP / DOWN / PARTIAL / UNKNOWN quorum states.
- Explainable endpoint, location, agent and shared-network incident hypotheses.
- Incident acknowledgement, notes, recovery, resolution and reopening.
- Alert routing, cooldowns, maintenance, escalation and durable delivery history.
- Optional schema-validated AI advice with redaction and usage budgets.
- Operator roles, CSRF-protected sessions and separate agent credentials.
- Integrated React dashboard, Prometheus metrics, structured logs and health checks.

Details: [architecture](docs/architecture.md), [security](docs/security.md),
[operations](docs/operations.md), [OpenAPI](docs/openapi.json),
[synthetic benchmarks and their limits](docs/benchmarks.md).

## Quick start: Docker Compose

Requirements: Docker with Compose, Python 3 and a running Docker daemon.

```sh
git clone https://github.com/kmpoltorak/network-reachability-analyzer.git
cd network-reachability-analyzer
python3 scripts/compose.py start
```

The helper builds the images, starts the controller and provisions two sample
agents through the real API. Without an existing `.env`, it generates private,
Git-ignored credentials and a URL for the optional local PostgreSQL container.
It starts that database and waits for its health check when the URL hostname is
`postgres`. A different hostname uses the selected external database instead.
It creates no monitoring targets and prints no secrets.

Open `http://127.0.0.1:8080`. Read the initial administrator credentials from your
private `.env`, then add authorized endpoints in **Endpoints**. Both sample agents
share one host; independent monitoring locations require agents on remote networks.

```sh
docker compose --profile local-db --profile agents ps
docker compose --profile local-db --profile agents logs -f controller agent-west agent-east
docker compose --profile local-db --profile agents down
```

Named volumes preserve data. `down --volumes` deletes it; use that only for a
deliberate reset. Back up PostgreSQL and agent identity volumes. The default service
binds to host loopback and uses HTTP on its private network. Configure a trusted
HTTPS reverse proxy and secure cookies before exposing it remotely.

### Choose a local or remote database

Set `NRA_DATABASE_URL` in the private `.env`. Existing installations must add this
variable using their current credentials; the helper preserves existing files.
Shell environment values override `.env`, following Docker Compose precedence.
For a new manually configured installation, copy `.env.example` to `.env`, run
`chmod 600 .env` and set `NRA_ADMIN_PASSWORD`. Its default URL selects the local
Docker database; set `POSTGRES_PASSWORD` for that database or replace the URL for
an external instance.

For the optional local database, the URL password must match `POSTGRES_PASSWORD`:

```dotenv
POSTGRES_PASSWORD=REPLACE_WITH_GENERATED_PASSWORD
NRA_DATABASE_URL=postgres://nra:REPLACE_WITH_GENERATED_PASSWORD@postgres:5432/nra?sslmode=disable
```

For a remote database, use the provider's hostname, database and URL-encoded
credentials. For a certificate trusted by the system CA store, an example is:

```dotenv
NRA_DATABASE_URL=postgres://nra:URL_ENCODED_PASSWORD@db.example.net:5432/nra?sslmode=verify-full&sslrootcert=system
```

Provider-specific CA certificates need a read-only mount and the corresponding
`sslrootcert` path in the URL. The database account must be able to run the schema
migrations. Only the controller connects to PostgreSQL. `POSTGRES_PASSWORD` is
needed only for the optional local container.

To start only the controller against a configured database:

```sh
docker compose up -d --build controller
```

To start a local database manually first, use
`docker compose up -d --wait postgres`. The `local-db` profile makes PostgreSQL
optional; explicitly targeting `postgres` activates that service. The helper
does this automatically for the local URL and can still start the sample agents.
Changing the URL selects another database; migrate existing data separately if
needed. An already running local database is preserved until explicitly stopped.

## Native development

Requirements: Go 1.27.2 or later, Node 20 (20.19 or later) or Node 22.12 or later,
pnpm 10.34.7 and PostgreSQL 17. CI and the Docker build use Node 22.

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
`bin/controller -config configs/controller.yaml`. The initial username is `admin`.
Bootstrap creates an account only if its username does not exist; changing the
environment password does not reset an existing account. Use the settings UI.

The default listener is `127.0.0.1:8080`. Secure session cookies require HTTPS;
configure `tls_cert` and `tls_key`, or terminate TLS at a trusted reverse proxy.
For localhost development only, set `NRA_SECURE_COOKIES=false`.

Build the frontend before Go: its assets are embedded into the controller.
Vite development mode proxies the API to `127.0.0.1:8080`.

Configuration form fields have a `?` help button describing their purpose, units and
relevant constraints. Hover or focus it for help, or click/tap to keep it open;
Escape, moving focus away or clicking elsewhere closes it. Administrators edit
controller and AI settings as individual fields in **Settings → Edit settings**.
These changes apply after controller restart; environment values take precedence.
Secret values remain in the environment. Structured label and escalation values
use JSON fields with their own help text.

**Auto-refresh** in the header selects Off, 5, 10, 30 or 60 seconds for data in the
current view. The default is 10 seconds. It applies immediately, preserves open
forms and filters, and is remembered in this browser when local storage is
available. It does not change agent check intervals. Monitoring views load data
once when the setting changes; Off then stops periodic refresh. To load data
again, change the interval or leave and reopen the view. Saved changes can also
load data. Controller and account settings are loaded on demand rather than polled.

**Theme** offers Light, Dark and System, with System selected by default. System
follows the operating system's appearance, including changes while the page is
open. The preference is remembered in this browser when storage is available.
Themes cover monitoring views, forms, status labels, charts and the login screen;
switching preserves the current view, filters and draft forms.

## Agent provisioning

Use **Agents → Provision agent** to set its name, region, network failure domain,
labels and capacity. The one-use token expires after an hour. On the remote host,
configure [agent.yaml](configs/agent.yaml), supply `NRA_PROVISION_TOKEN` in a private
environment file and run `bin/agent -config /path/to/agent.yaml`.

Agents only need outbound controller and target access. Their private mode-0600
state file holds identity, credential and pending results. Preserve it across
restarts. Rotation revokes the old credential immediately: stop the service,
replace `token` in that private file and restart. Agents cannot manage inventory.

### Linux service installation

Build a Linux binary, then install the provided systemd service on the agent host:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/nra-agent-linux-amd64 ./cmd/agent
sudo sh scripts/install-agent.sh ./bin/nra-agent-linux-amd64 --no-start
sudoedit /etc/nra-agent/agent.yaml
sudoedit /etc/nra-agent/agent.env
sudo systemctl start nra-agent
sudo journalctl -u nra-agent -f
```

Configure the HTTPS controller URL and a one-use provisioning token before the
first start. The installer creates a dedicated system user and enables autostart.
For ARM64 builds, updates, credential rotation, permissions and uninstall, see
[the Linux service guide](docs/linux-agent.md).

## Endpoints and monitoring modes

The default policy is sharded: one agent, 10-minute interval, 5-second overall
DNS/connect deadline. Replicated policies compare independent agents. A fresh
quorum with disagreement gives PARTIAL; missing observations do not count as TCP
failures. Insufficient evidence gives UNKNOWN. See the exact
[freshness and quorum rules](docs/architecture.md#freshness-and-quorum).

Changing an endpoint's host or port expires its queued/in-flight checks, clears
current observations and returns its status to UNKNOWN until new checks finish.
Status transition history is retained. Renaming an endpoint preserves its checks.
Result submissions accept up to 512 observations regardless of scheduler batch
size, so reducing that setting does not block an agent's persisted result queue.
If a batch contains an expired lease, the agent retries its results individually
and retains any unsent results across outages and restarts.

Scheduling selects the oldest due targets and waits for their row locks within
the existing database and request timeouts, so a short aggregation lock does not
skip a target. Scheduling, result ingestion and bulk inventory edits acquire target
locks in ID order before touching assignments. Pending work is counted before
expired-task cleanup; capacity freed by cleanup is available on the next tick.

Imports accept text `example.com:443`, `192.0.2.1:80`, `[2001:db8::1]:443`, CSV with
`host,port` and optional `name`, [YAML](configs/endpoints.yaml), or separate
[hosts](configs/hosts.txt) and [ports](configs/ports.txt). The Cartesian product
requires explicit confirmation. Preview validates and deduplicates; apply rejects
an import with errors. Each import is limited to 10,000 rows and 1 MiB.
File fields support drag and drop or clicking/keyboard selection, show the selected
filename, and accept one file at a time. This also applies to the separate host and
port lists. Replacing a file clears the previous content and preview before reading
it; a rejected or unreadable file cannot leave an old import ready to apply.

Endpoints support single deletion and bulk actions on individually selected rows
or the current page. Groups, policies, alert rules, destinations and maintenance
windows support single deletion and confirmed deletion of the selected entries
on the current page. Their `POST /api/v1/{resource}/bulk-delete` routes accept
`{"ids":["entry-id"]}` for 1..1000 IDs and require the same role as single deletion,
plus CSRF. Each batch is atomic: missing entries, the protected default policy
or blocking endpoint references reject the whole batch. Groups and policies
require the operator role; alert configuration requires an administrator.
All GUI bulk deletion actions ask for confirmation with the selected count and
then require typing `DELETE`. Canceling either step or entering different text
sends no deletion request. Single deletion uses one confirmation.

## API

[OpenAPI](docs/openapi.json) documents `/api/v1`. Operators log in at `/api/v1/auth/login`;
mutations send the returned session cookie and `X-CSRF-Token`. Agents use separate
bearer credentials. JSON requests require `Content-Type: application/json`.
An authenticated endpoint request body is:

```json
{"host":"example.com","port":443,"name":"Example HTTPS","enabled":true,"policy_id":"default"}
```

Health endpoints: `/healthz`, `/readyz`. Prometheus: `/metrics`, authenticated with
an operator session or bearer `NRA_METRICS_TOKEN` of at least 32 bytes.
Metrics include database query-duration histograms and errors, plus current-UTC-day
LLM tokens and estimated costs with separate budget reservations. Their scope and
reset rules are documented in [operations](docs/operations.md#database-and-ai-metrics).

## Incidents, AI and alerting

Examples of deterministic hypotheses:

- Fresh failure quorum without successes: possible endpoint failure.
- One location fails while another succeeds: possible location-specific failure.
- Missing agent heartbeat: possible agent failure; missing checks are not TCP failures.
- Multiple targets fail in one domain: possible shared-network failure with sampled evidence.

The incident UI shows supporting observations, contradictions, timeline, notes and
actions. Deleting an endpoint, individually or in bulk, resolves its endpoint
incident with the timeline reason `resolved due to endpoint deletion`. Evidence and
incident history remain subject to retention. Older orphaned endpoint incidents
are repaired in batches during alert evaluation. Deletion does not trigger a
recovery notification; notifications already queued can still be delivered.
Agent and shared-network incidents have independent lifecycles and are not closed
by deleting a sampled endpoint. Missing or stale observations do not imply recovery.

Administrators can permanently delete a `RESOLVED` incident from its detail view,
or select resolved rows (including the current page) and delete them together,
after confirmation. The API provides `DELETE /api/v1/incidents/{id}` and
`POST /api/v1/incidents/bulk-delete` with `{"ids":["incident-id"]}` for 1..1000
IDs, a valid session and CSRF token. Bulk deletion is atomic: a missing ID or an
active incident rejects the whole selection. The API rejects active incidents
with 409 and other operator roles with 403. Deletion removes its timeline, AI analyses and delivery records;
requests or notifications already being sent cannot be recalled. A continuing
fault can create a new incident. GUI classification labels, including automatic
timeline entries, use spaces; API classification identifiers retain underscores.

AI is optional and advisory. Configure a compatible `/v1` API base or an
Ollama server, select a model and supply `NRA_LLM_API_KEY` when needed. No LLM
credentials are needed for normal monitoring or alerts. Model output cannot change
monitoring facts, execute commands or perform remediation.
An [optional local Ollama smoke test](docs/operations.md#local-ollama-smoke-test)
exercises the real adapter and validates model output using synthetic evidence.
Analysis context includes a bounded time window, related incident history, state
transitions and earlier incident measurements for latency comparison. Current and
historical identities share redaction aliases; operator notes and diagnostics are
excluded. See [AI context limits](docs/operations.md#ai-providers).

Configure notification destinations and rules in the UI. Slack secret URLs use
`url_env`; tokens/passwords use `secret_env`, referencing `NRA_NOTIFY_*` variables.
SMTP requires STARTTLS. Rules route by severity, classification, labels, group and
region. Unchanged evidence is deduplicated; recovery can trigger a separate message.
The per-destination admission cap also applies when deferred notifications resume.
See [notification configuration](docs/operations.md#notifications).

## Tests and capacity

Run these commands from the repository root after building the frontend as shown
in Native development. Go tests embed that production build.

```sh
# A dedicated test database is recommended; tests create and drop private schemas.
export NRA_TEST_DATABASE_URL='postgres://localhost/nra_test?sslmode=disable'
go test -race ./...
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
(cd web && corepack pnpm test && corepack pnpm build)
```

Without `NRA_TEST_DATABASE_URL`, PostgreSQL and end-to-end HTTP tests explicitly
skip. No paid model calls or external notification accounts are used in tests.
`make check` and CI run the pinned Go vulnerability scanner against the current
Go vulnerability database; access to that database is required.

Browser tests use Chromium against the embedded production frontend, a real
controller and agent, local TCP listeners and a disposable PostgreSQL schema:

```sh
(
  cd web
  corepack pnpm build
  corepack pnpm exec playwright install chromium
  corepack pnpm test:browser
)
```

Set `NRA_TEST_DATABASE_URL` first. The suite checks desktop and mobile viewports,
endpoint checks and edits, incident actions, import validation, viewer controls,
configured agent health and logout. It also checks configuration help, keyboard
and touch interactions, and persistence of individual controller and AI fields.
Browser reports and failure traces stay
Git-ignored; CI retains failure diagnostics as artifacts. Docker builds exclude
test reports, logs and generated caches; CI checks the actual build context.
The live fixture allows a margin between heartbeat cadence and agent expiry;
a separately stale agent still verifies the configured health window.

CI also builds and exercises the complete Compose deployment. PostgreSQL tests
create and drop isolated schemas. Real TCP tests use local listeners; controller
load tests synthesize observations and make no probes to monitored targets.
CI also drops TCP SYN packets inside a private Linux network namespace to verify
the actual connection deadline. No host firewall or external target is used.

[Measured benchmarks](docs/benchmarks.md) cover 10k, 50k and 100k synthetic endpoints.
They are not a real-network or agent capacity guarantee. More agents help only
while the controller, PostgreSQL and network have sufficient resources.

The [isolated runtime drill](docs/runtime-validation.md) exercises actual HTTP/TCP
agents, two controllers, sampled container CPU/RAM, process loss, a failure wave
and database/agent-state restoration in a separate Docker project.
See [backup and restore](docs/backup-restore.md) for deployment recovery steps.

## Operational limits

- Aggregation refresh is asynchronous and bounded; large inventories can delay stale-state updates.
- Physical independence depends on correctly placed and labelled agents.
- At-least-once notification delivery can repeat after remote acceptance and a worker crash.
- Shared incident evidence is sampled; classifications remain hypotheses.
- Saved settings apply on restart and environment overrides win. Secrets stay outside the UI.
- Default retention is 30 days for transitions and resolved incidents; raw history is opt-in.

Startup, authentication, agent and delivery troubleshooting is covered in
[operations](docs/operations.md). Security boundaries are documented in
[security](docs/security.md).
