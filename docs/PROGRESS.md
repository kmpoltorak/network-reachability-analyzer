# Implementation progress

Plan approved by the user on 2026-10-17. Branch: `feat/platform`.

## Architecture

One modular Go controller serves `/api/v1` and embedded React assets. Agents only
make outbound HTTPS requests. PostgreSQL stores configuration, expiring task
leases, current observations, transitions, incidents, analysis and alert jobs.
Workers use bounded batches and PostgreSQL row locks; no message broker.

Trust boundaries: operator sessions have roles and CSRF protection; provisioned
agents can only lease and complete their own checks. Passwords and opaque tokens
are hashed. LLM output is advisory and cannot run commands or change monitoring.
Outbound notification/analysis destinations require administrator configuration.

## Verification

- Source specification and repository instructions read.
- Repository initialized on a feature branch; no initial remote commits.
- Required Ponytail and Ponytail Review skills found and read.
- Available: Go 1.27.2, Node 20.19.0, npm 10.8.2.
- Docker client exists, but its daemon is not running.
- GitHub authentication needs verification outside the network sandbox.

## Verified checkpoint

- Controller and agent packages compile; React production build succeeds.
- Unit tests cover classification, quorum, input imports, agent selection,
  provider adapters and notification adapters.
- PostgreSQL integration tests cover replicated assignments, idempotent results,
  lease fencing and reopening the controller storage after restart.
- Full HTTP test covers operator login, CSRF, endpoint creation, actual agent
  registration, live local TCP success/refusal, incident actions and role boundaries.
- Durable agent queue, retention/configuration, alert deduplication, recovery,
  maintenance, analysis queue limits and provider outage tests pass.
- `go test -race ./...` passes with the test PostgreSQL database.
- React component/API tests pass (2 tests); TypeScript and Vite build pass.
- pnpm was used after npm 10 and 11 both failed inside their dependency resolver.
- Sabotage check: removed healthy-agent filtering from aggregation; the `offline`
  subtest of `TestAggregateMissingStaleAndConflictingEvidence` failed with DOWN
  instead of UNKNOWN. Restored the filter afterward.
- Initial Ponytail Review: removed the unused `clean` Makefile declaration.

## Work remaining

- Complete correctness/readability review, Ponytail Review and sabotage checks.
- SMTP TLS integration test and additional failure/concurrency coverage.
- Synthetic load generator and measured benchmarks.
- Configuration examples, OpenAPI, deployment files, CI and complete documentation.
- Linux systemd service and installation workflow, as requested for the end.
- GitHub checkpoint pushes, final PR and green CI.

Additional requirement (2026-10-17): finish with a Linux systemd agent service,
installer, dedicated service user, restrictive file permissions, and README
instructions for installation, logs, upgrades and removal.
