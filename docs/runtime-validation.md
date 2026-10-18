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
its bounded readiness/convergence timeouts can fail under insufficient capacity.
It removes its own containers, volumes and image tags on completion or failure.
Reports and temporary credentials/state dumps remain Git-ignored. CI runs 1,000
endpoints and retains the successful `runtime-report` artifact.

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
