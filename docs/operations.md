# Configuration and operations

## Configuration

Precedence: defaults, YAML, saved non-secret settings, environment. Settings saved
in the UI apply when the controllers restart; restart all replicas when changing
health or lease policies. Secrets always come from the environment.

**Settings → Edit settings** provides separate controller and AI fields. Each
configuration field has a question-mark button for its meaning, units and
constraints. Hover, focus, click or tap to show help; Escape closes it without
closing the form. Decimal AI cost estimates are accepted. The form saves the
existing nested configuration structure; provider credentials, database URLs,
bootstrap passwords and TLS private-key paths remain outside the editor.

The GUI header's **Auto-refresh** setting is a local browser preference for all
roles: Off, 5, 10, 30 or 60 seconds, initially 10. Monitoring views load data once
when the setting changes and start the selected schedule; Off disables periodic
reads. Controller and account settings remain on demand.
Forms and filters stay open, and navigation or saved changes may still fetch
data. With Off selected, change the interval or leave and reopen the view to load
data again. No controller restart is required and agent monitoring intervals are
unaffected. If browser storage is unavailable, the selection lasts for the
current page session.

**Theme** is another browser preference available to every role: Light, Dark or
System (default). System follows the operating system immediately when its
appearance changes. The palette also applies to dialogs, import fields, charts,
status labels and the login card. Preferences are kept locally when storage is
available; blocked storage keeps theme switching usable until the page reloads.

Required: `NRA_DATABASE_URL` and a 12–72 byte `NRA_ADMIN_PASSWORD`. Other overrides
use uppercase YAML names with `NRA_`: `NRA_BATCH_SIZE`, `NRA_LEASE_SECONDS`,
`NRA_HISTORY_DAYS`, `NRA_LLM_COOLDOWN_SECONDS`, etc. See
[controller.yaml](../configs/controller.yaml) and
[the environment mapping](../internal/config/config.go).

Native controllers read the exported process environment. Docker Compose passes
only variables declared under the controller service's `environment` in
[compose.yaml](../compose.yaml). To add a custom override, declare it there or in
a private Compose override and recreate the controller. A value in `.env` alone
is used for Compose interpolation; it is not automatically passed to the process.
`NRA_DATABASE_URL` is explicitly forwarded and selects either a local or remote
PostgreSQL instance. The optional `local-db` profile is described in
[the database setup](../README.md#choose-a-local-or-remote-database).

Defaults: batch 100, agent considered unavailable after 90 seconds, lease 120
seconds, 10,000 pending tasks, raw history off, transitions/resolved incidents
retained 30 days. The minimum lease is 65 seconds, covering the maximum 60-second
check deadline. Agents heartbeat every 15 seconds.

## AI providers

Use `provider: compatible` with a base such as `https://api.openai.com/v1`, or
`provider: ollama` with the server root. Select a model explicitly. Compatible
providers must support `chat/completions`, `max_completion_tokens` and JSON Schema
`response_format`; other protocols require an adapter. Reference:
[official Chat Completions API](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create).

Set `NRA_LLM_API_KEY` if required. Standard tests use local fake responses. Daily
reservations use UTC boundaries and worst-case input/output token budgets before
dispatch. Failed/interrupted requests keep their reservation. Cost limits depend
on the token prices you supply and are not provider billing totals.

Input uses a conservative byte-based token budget; oversized evidence is rejected
and the failure appears in analysis history. Material incident changes are debounced
and respect cooldown. Unchanged unresolved significant incidents are reconsidered
after at least an hour. Manual reanalysis also respects cooldown.

Each queued analysis snapshots its evidence and the configured correlation time
window. Context contains up to 32 current observations, 16 earlier observations
from the last four incident evidence snapshots, 32 status transitions and five
related incidents. Earlier measurements include their timestamps and latency;
they are sparse incident snapshots, not continuous endpoint latency history.

Related history matches endpoint IDs, the same agent for an agent-only incident,
or the same nonempty network/region pair, within configured history retention.
It includes classification, severity, state, timestamps and affected counts.
Titles, operator notes and raw diagnostics are omitted. Missing-observation counts
describe the latest stored aggregates for at most 32 representative endpoints,
not the entire inventory. Redaction aliases are consistent across all observation
and transition sources. Model citations must reference supplied observations.

### Local Ollama smoke test

Start a separate CPU-only container with its API bound to host loopback. The model
is stored in its own Docker volume; no application database or credentials are
used. These commands follow [Ollama's Docker setup](https://docs.ollama.com/docker).
The small [qwen2.5:0.5b model](https://ollama.com/library/qwen2.5:0.5b) is sufficient
for an integration check; this is not an evaluation of diagnostic quality.

```sh
docker run --rm -d --name nra-ollama-test -p 127.0.0.1:11434:11434 \
  -v nra-ollama-test:/root/.ollama --memory=2g --cpus=2 ollama/ollama:latest
docker exec nra-ollama-test ollama pull qwen2.5:0.5b
NRA_TEST_OLLAMA_MODEL=qwen2.5:0.5b go test -count=1 -v \
  -run '^TestLocalOllamaAnalysis$' -timeout 3m ./internal/analysis
docker stop nra-ollama-test
```

The test sends only synthetic, redacted observations to `127.0.0.1:11434`, uses
the production adapter and output/citation validator, and requires reported token
usage. It fails if an explicitly selected model is unavailable, times out or
returns invalid output. Standard tests skip it when `NRA_TEST_OLLAMA_MODEL` is
unset. It does not download a model automatically or assert a particular diagnosis.
Record the image digest, Ollama version and model digest when recording results;
the `latest` tag and model tags can change. Stopping this disposable container
removes it; its named volume retains the downloaded model for the next run.
If a container with this name already exists from an earlier run, use
`docker start nra-ollama-test` instead of creating another one.

The [recorded smoke result](benchmarks/ollama-smoke.json) used Ollama 0.40.6 and
qwen2.5:0.5b with two CPU cores and 2 GiB of container memory. It passed adapter,
schema/citation and token-usage checks. The model's summary incorrectly described
two endpoints for observations of one endpoint. This is a concrete limit of this
small-model trial: structural validation does not establish factual accuracy.

## Notifications

Create a destination, then reference its ID in a rule:

| Channel | Fields | Secret source |
|---|---|---|
| HTTP webhook | kind=webhook, url or url_env | optional bearer secret_env |
| Slack | kind=slack, url_env | entire secret webhook URL in NRA_NOTIFY_* |
| SMTP | kind=smtp, smtp_host, smtp_port, smtp_user, from, to | password secret_env |
| Telegram | kind=telegram, chat_id | bot token secret_env |

Public URLs cannot embed credentials or query strings. Keep secret webhook URLs
in environment references. SMTP requires verified STARTTLS; implicit TLS on port
465 is not implemented.

Compose forwards the example notification variables listed in `compose.yaml`.
For a custom `NRA_NOTIFY_*` reference, also add that variable to the controller
service's environment; placing it in `.env` alone does not forward it into a container.

The pending delivery queue is capped at 1,000, with four workers per controller,
five attempts and exponential backoff with jitter. At most 20 new notifications
per destination per minute are admitted. Excess and maintenance events are recorded
as suppressed and reconsidered. Acknowledgement stops new problem evaluation and
escalation; an already queued message may still be delivered. Recovery is separate.

Deferred records retain their original creation timestamps. The admission window
also counts their latest scheduling/send time, so ending maintenance or retrying
an old suppressed wave cannot release the whole backlog at once. This conservative
window can delay further admissions after retries; it does not rewrite history.

## Backups and upgrades

Back up PostgreSQL and all agent state directories/volumes. Test restores before
upgrading. Migrations run transactionally at startup under an advisory lock.
Recreating containers should preserve named volumes. Never remove volumes as a
routine upgrade step.

Use the [backup and restore procedure](backup-restore.md) for a stopped-worker
backup, restoration into a fresh database and agent credential/state recovery.
The [isolated runtime drill](runtime-validation.md) checks this flow with test data.

The Compose helper preserves `.env` and agent identities. If an unused one-hour
provisioning token expires before an agent first starts, remove only the matching
`NRA_PROVISION_TOKEN_WEST` or `_EAST` line and rerun the helper. Do not delete a
working identity to rotate credentials.

## Troubleshooting

| Symptom | Check |
|---|---|
| Startup fails | PostgreSQL, startup validation, password length, TLS files |
| Browser stays signed out | HTTPS, secure cookies, same-origin API |
| Login rate limited | Retry after 15 minutes; direct client address is the rate-limit key |
| Registration fails | One-use token expiry/consumption, HTTPS certificate trust |
| Agent state rejected | Mode 0600, writable parent directory, intact state file |
| UNKNOWN | Policy enabled, matching labels, healthy agents, enough fresh replicas |
| Task backlog | Capacity, pending-task age, database latency, scheduler batch |
| PARTIAL | Compare per-agent observations and failure domains |
| AI failure | Provider protocol, model, key, schema, input/daily budgets |
| Notification failure | Delivery history, environment references, remote status, SMTP STARTTLS |
| Compose failure | Running Docker daemon, Compose version, .env permissions, container logs |

Container logs: `docker compose --profile agents logs`.
Logs are structured JSON on stdout. Metrics cover queue pressure, check outcomes,
latency buckets, controller heap/goroutines, database connections, incidents, AI
activity and delivery outcomes. Background-operation duration counters cover main
engine loops.

### Database and AI metrics

| Metric | Meaning |
|---|---|
| `nra_database_query_duration_seconds` | Cumulative histogram for completed pgx Query, QueryRow and Exec calls |
| `nra_database_query_errors_total` | Completed calls returning an error, including cancellation |
| `nra_llm_requests_today` | Attempts with a reserved budget in the current UTC day |
| `nra_llm_input_tokens_today`, `nra_llm_output_tokens_today` | Provider-reported usage from successful analyses completed today |
| `nra_llm_reported_estimated_cost_today` | Estimated cost of those successful analyses at configured token prices |
| `nra_llm_reserved_tokens_today`, `nra_llm_reserved_estimated_cost_today` | Conservative reservations for today's attempts, including failures/interruption |

Database timing is process-local and resets when that controller restarts. It
includes row consumption for Query/QueryRow, but excludes waiting to acquire a
pooled connection. It has fixed buckets, includes failed calls and retains no SQL
text or parameters. Scrape each controller separately when running replicas.

AI day values are gauges, reset at midnight UTC and read shared PostgreSQL state.
They must not be summed across controller replicas. Failed requests can incur
provider charges without reported usage; reservations are not billing totals.
