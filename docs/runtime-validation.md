# Isolated process validation and restore drill

Run the actual controller and agent images against a private PostgreSQL and TCP
target. A randomly named Docker Compose project owns all containers and volumes.
It uses an internal RFC 5737 subnet, explicit example.net host aliases and disabled
HTTP proxies. No ports are published; the Linux driver reaches controller APIs
directly over its local private bridge. It does not use the normal deployment's
`.env` or volumes.

```sh
python3 -m tests.runtime_validation --endpoints 1000 --output runtime-results/report.json
```

Requirements: a Linux host running Docker with Compose, Python 3.11 or later, and
enough resources to build/run the images. The driver accepts 40–10,000 endpoints;
run it on the Docker host, not through a remote Docker context. Docker Desktop's
private bridge is inside its VM and cannot be used directly by this host driver.
Its bounded readiness/convergence timeouts can fail under insufficient capacity.
It removes its own containers, volumes and image tags on completion or failure.
Reports and temporary credentials/state dumps remain Git-ignored. CI runs 1,000
endpoints and retains the successful `runtime-report` artifact for three days.

## Scenarios

1. Two controller processes share PostgreSQL. Three real outbound agents perform
   replicated checks with capacity/batch 64 and a one-second poll interval. The
   controller scheduler batch is 200. Each endpoint uses a different private host
   alias; all aliases point to one test TCP listener. The first round measures
   actual HTTP task/result transport and TCP connections, including agent startup.
2. Kill a controller and the agent holding a deliberately slow check against an
   unused private subnet address. Surviving processes must finish the same task
   after the actual 65-second lease expiry. Restarted agents retain their IDs.
3. Change targets to a closed private port. All endpoints must become DOWN and
   produce endpoint incidents. A local webhook receives real notifications while
   the destination admission cap suppresses the rest of the wave.
4. Stop workers and back up PostgreSQL with pg_dump plus private agent state.
   Restore into a separate database and compare every public table's contents.
   Reject an empty dump, restore the agent files as their unprivileged user, check
   mode 0600, and verify incident acknowledgement/notes and agent identities.
5. Restart against the restored database. Every agent must produce a new heartbeat
   and the deployment must successfully monitor every endpoint again.

## Measurements and limits

The JSON report records first-round observations/s, scheduling delay, lease recovery
and database restore time. Docker stats samples each running component throughout
the drill, recording CPU percent and memory usage. Reported maxima are sampled
maxima, not guaranteed peaks. CPU 100% represents one logical core; values can
exceed 100%. Sampling includes periodic workers, health checks and runtime overhead.
Build time is outside container resource measurements; first-round time includes
agent image startup. Docker engine CPU count/memory and the tested Git revision
are included. Scraping itself has overhead.

This is one host and one private target listener. Host aliases are resolved from
the containers' hosts files; this does not measure remote DNS, geographic latency,
independent failure domains or production network capacity. Extra controllers and
agent labels do not establish physical independence. Synthetic inventory benchmarks
and their different methodology remain in [benchmarks](benchmarks.md).

## Recorded run

[Full JSON report](benchmarks/runtime-1000.json), from the successful
[CI run](https://github.com/kmpoltorak/network-reachability-analyzer/actions/runs/39114445685)
on 2026-10-18, revision `a9052ff`. Docker 28.0.4 on Linux x86_64 reported two logical
CPUs and 8,323,969,024 bytes of memory. These are resources visible to the Docker
engine, not dedicated hardware or a production capacity estimate.

| Measurement | Result |
|---|---:|
| Endpoints / observations in first replicated round | 1,000 / 2,000 |
| First round, including agent startup | 16.71 s |
| First-round aggregate observation rate | 119.70/s |
| Mean schedule-to-check-start delay | 5,413.02 ms |
| Abandoned-task recovery, including 65-second lease | 68.00 s |
| Failure wave to DOWN/incidents plus sent/suppressed notifications | 15.43 s |
| Maximum admissions in an observed one-minute window | 20 |
| Database restore plus all-table comparison | 2.78 s |
| Public tables compared before starting recovered workers | 26 |

The scheduling delay includes waiting for agents to start after inventory creation.
The observation rate covers one short round. It is not a sustained throughput or
saturation measurement. Recovery also verified incident acknowledgement/notes,
three stable agent identities with new heartbeats, mode-0600 state files and every
endpoint UP after another real check round. An empty archive was rejected.

| Component | Samples | Mean CPU % | Sampled max CPU % | Sampled max memory, MiB |
|---|---:|---:|---:|---:|
| agent-east | 36 | 0.21 | 0.68 | 10.66 |
| agent-north | 36 | 0.20 | 0.81 | 10.99 |
| agent-west | 18 | 0.36 | 0.83 | 10.35 |
| controller | 19 | 11.55 | 33.45 | 12.22 |
| controller-two | 38 | 11.09 | 21.35 | 12.96 |
| PostgreSQL | 40 | 32.08 | 88.01 | 152.60 |
| Private TCP/webhook target | 40 | 0.09 | 0.64 | 12.34 |

Means include the idle lease wait; brief TCP bursts can fall between samples.
PostgreSQL had the highest sampled CPU and memory in this run. This does not prove
which component would saturate first under sustained load. Killed/stopped processes
have fewer samples. The report retains each sample's phase and component.
