# Architecture and correctness rules

The controller is one Go application. PostgreSQL is its source of truth. Agents
make outbound HTTP requests (HTTPS by default), receive TCP assignments and never
connect to PostgreSQL. React assets are embedded with `embed` and share the API
origin. No separate frontend process is needed in production.

## Scheduling and delivery

Enabled endpoints are selected incrementally by indexed `next_due`. Oldest due
work goes first, irrespective of group, and each completed scheduling decision
advances the endpoint's due time with 0–5% jitter. A bounded pending-task limit
provides backpressure. An endpoint cannot start another round while queued or
leased tasks from its previous round remain active.

Sharded policies create one slot. Replicated policies create the configured
number of slots, preferring different region/network label pairs. Label diversity
is operator-supplied metadata; it does not prove physical independence.

Agent capacity limits leased tasks. Reservations are bounded to twice capacity.
Offline or disabled agents lose queued reservations. Leased tasks wait for their
lease to expire. The scheduler then generates a new lease token and may assign
the task again. A task expires after its deadline or five expired leases.

```mermaid
stateDiagram-v2
  [*] --> queued
  queued --> leased: eligible agent acquires
  leased --> done: current owner and token submit valid result
  leased --> queued: lease expires, retry budget remains
  queued --> expired: deadline or monitoring disabled
  leased --> expired: deadline or retry budget exhausted
```

The system implements at-least-once delivery and idempotent processing. Task ID,
agent ID, endpoint ID, scheduled timestamp and lease token must all match.
Expired or replaced holders get HTTP 409. A completed task can be acknowledged
again without adding another observation. Per-agent upserts reject older schedule
times. Completed task identities are retained for 24 hours.

PostgreSQL advisory locks serialize scheduling decisions and job budget
reservations. Selected due targets are locked in ID order before any assignment
updates, matching result ingestion and bulk inventory edits. The scheduler waits
for aggregation locks instead of skipping the same target on successive ticks;
the database lock timeout remains three seconds. It then restores due-time order
before creating rounds. Capacity reclaimed by expired-task cleanup is available
on the next scheduling tick. Queue claims still use `FOR UPDATE SKIP LOCKED`.
Results, current observations and counters commit together. Shared metric row
locks are taken in a consistent order to avoid ingestion deadlocks.

## Freshness and quorum

Aggregation uses observations from the newest observed scheduling round only.
An observation counts if its agent is enabled and has a recent heartbeat, its
scheduled time is within the policy's freshness window, and the agent matches
the policy selector. Old observations from removed agents cannot fill a new
round's quorum.

| Evidence | State |
|---|---|
| Fewer fresh healthy-agent observations than quorum | UNKNOWN |
| Quorum available, both success and failure present | PARTIAL |
| Success count reaches quorum, with no fresh failure | UP |
| Failure count reaches quorum, with no fresh success | DOWN |
| Monitoring disabled | UNKNOWN |

Missing observations and offline agents never count as TCP failures. Changes are
written to `transitions`; unchanged raw observations are not retained by default.
One-minute aggregate activity buckets support six-hour dashboard trends and are
retained for seven days. Optional raw-result retention is configured in hours.

## Deterministic correlation

- DOWN with enough fresh failures: `POSSIBLE_ENDPOINT_FAILURE`.
- Conflicting fresh observations: `POSSIBLE_LOCATION_SPECIFIC_FAILURE`.
- Failures across enough endpoints in one failure domain:
  `POSSIBLE_SHARED_NETWORK_FAILURE`.
- Overdue agent heartbeat: `POSSIBLE_AGENT_FAILURE`.
- Failed observations without enough quorum: `INSUFFICIENT_EVIDENCE`.

The correlation window and thresholds are configurable. Incidents have stable
fingerprints and supporting evidence snapshots. Evidence signatures ignore
changing timestamps, preventing identical checks from creating repeated incident
versions. Shared incidents retain total affected counts and bounded representative
observations. These are hypotheses, not confirmed root causes.

An endpoint incident recovers when a fresh success quorum is observed. UNKNOWN
does not resolve an outage. Shared incidents require no remaining recent failures
in their domain and recovered sampled endpoints. Agent incidents recover after
heartbeat recovery or administrative disabling. Operators can acknowledge, add
notes, resolve and reopen incidents. Manual resolution is retained until evidence
materially changes or an operator reopens the incident.

## Database layout

The embedded SQL migration is in `internal/storage/schema/001.sql` and applied
transactionally under a migration lock. `schema_migrations` records its version.

| Data | Tables |
|---|---|
| Operators and sessions | operators, sessions, login_attempts |
| Agent identity | agents, agent_credentials, provision_tokens |
| Inventory | endpoints, groups, policies |
| Monitoring | assignments, latest_results, endpoint_state, transitions, raw_results |
| Incidents | incidents, incident_events |
| Advisory AI | analyses, llm_daily |
| Alerting | alert_rules, destinations, maintenance, deliveries |
| Operations | controller_settings, system_stats, metric_samples |

Database connections, statements and lock waits have explicit limits. Retention
runs hourly. Back up PostgreSQL, including configuration, credentials, incidents
and job state; agent state files also need independent backups.
