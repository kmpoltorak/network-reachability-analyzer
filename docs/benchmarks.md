# Reproducible synthetic controller benchmarks

These measurements exercise PostgreSQL-backed scheduling, leasing and result
ingestion. **They do not perform TCP connections, DNS lookups or HTTP agent
transport.** They are not evidence of monitoring 100,000 real hosts.

For real process/HTTP/TCP resource measurements, failover and backup restoration,
see the separate [isolated runtime validation](runtime-validation.md).

## Method

`cmd/loadgen` creates a randomly named schema in `NRA_TEST_DATABASE_URL`, applies
the actual migrations, registers synthetic agents, and inserts unique endpoint
names under `example.net`. It calls the same `Schedule`, `Acquire` and `Ingest`
methods as the controller API. It creates success observations without calling
the TCP checker. The schema is removed when the run finishes.

Each run uses batch size 500, four agents with capacity 500, and an interval of
one day to avoid repeat rounds. The replicated run uses three observations per
endpoint. One task lease is deliberately expired and re-leased; the storage pool
is closed and reopened halfway through. The benchmark measures this recovery
overhead. It aggregates and correlates a **sample of 1,000 endpoints**, not the
entire inventory. All observations are successful, so this does not measure a
large incident or notification storm.

The benchmark drives the engine in a tight loop. The running controller instead
has a one-second scheduling tick and defaults to batches of 100. Its default
throughput must not be equated with these tight-loop results.

## Recorded environment

Measured 2026-10-17 on macOS 26.6.2, Intel Core i7-1068NG7 at 2.30 GHz, eight
logical CPUs, 32 GiB RAM, Go 1.27.2, PostgreSQL 17.11. PostgreSQL and the generator
ran on the same host. No hardware isolation, disk characterization or repeated
statistical trials were performed. Background host activity can affect results.

## Recorded results

| Endpoints | Replicas | Results | Engine time (s) | Synthetic results/s | Schedule batch p95 (ms) | Ingest batch p95 (ms) | Mean scheduling delay (ms) |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 10,000 | 1 | 10,000 | 10.543 | 948.5 | 377.2 | 85.7 | 335.8 |
| 50,000 | 1 | 50,000 | 49.571 | 1,008.6 | 387.3 | 96.6 | 294.8 |
| 100,000 | 1 | 100,000 | 98.396 | 1,016.3 | 408.6 | 68.1 | 286.7 |
| 10,000 | 3 | 30,000 | 23.800 | 1,260.5 | 311.7 | 46.7 | 6,111.8 |

Raw application reports: [10k](benchmarks/10000.json),
[50k](benchmarks/50000.json), [100k](benchmarks/100000.json),
[10k replicated](benchmarks/10000-replicated.json).

At 100k, the process used 28.63 user CPU seconds and 28.06 system CPU seconds
over 113.96 wall seconds including seeding, sampling and cleanup. Peak resident
set size was 16,752,640 bytes. The application report's final Go heap size is a
snapshot, not peak process memory. Total allocated heap bytes include memory
reclaimed by garbage collection. PostgreSQL CPU/memory and physical I/O were not
measured separately. There is no separate real agent process in this benchmark.

## Reproduce

Use a disposable database with permission to create and drop schemas:

```sh
export NRA_TEST_DATABASE_URL='postgres://localhost/nra_benchmark?sslmode=disable'
go build -o bin/loadgen ./cmd/loadgen
bin/loadgen -endpoints 10000
bin/loadgen -endpoints 50000
bin/loadgen -endpoints 100000
bin/loadgen -endpoints 10000 -replicas 3
```

Use `/usr/bin/time` or your operating system's profiler for CPU and resident
memory. Larger runs are accepted up to two million endpoints but have not been
measured here. CI runs 100 endpoints with three replicas as a correctness smoke
test, not as a performance measurement.

## Limits and bottlenecks

- Scheduling currently uses per-task SQL operations inside bounded transactions.
- Result metrics share counter rows and serialize concurrent writers briefly.
- Agent selection considers at most 4,096 online agents per scheduling pass.
- Aggregation refreshes a bounded rotating batch; inventory size and database
  latency determine how long it takes for UI state to reflect stale observations.
- Replication multiplies network checks, task rows and ingestion volume. The
  replicated sample shows increased queueing delay even with higher result rate.
- Additional agents increase TCP capacity while controller, database and network
  resources remain sufficient. They do not remove these central bottlenecks.
- Real DNS delays, connection timeouts, socket limits, HTTP overhead and slow
  networks require separate load tests in the intended deployment environment.
