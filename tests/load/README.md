# Load benchmark (control plane, MOCK devices)

`make load` (= `tests/load/run.sh`) provisions an isolated environment and measures the control plane at
1, 5, 10, 25, 50 and 100 devices:

- a fresh `droidfleet_bench` database (dropped/recreated each run),
- a throwaway Ed25519 entitlement key and a signed 1-day entitlement for the demo tenant
  (200 devices / 100 concurrent run-devices),
- a control plane on `127.0.0.1:8090` (embedded NATS) and one mock worker (`MOCK_BOOT_MS=300`),
- the driver in `tests/load/bench`.

For each size it measures: create→running latency per device, time for all devices to be running,
synthetic-app install time, one run of the seeded demo workflow across all devices (wall time,
per-device duration from server timestamps, success count), stop+delete time, and the control
plane's RSS (point sample).

## What these numbers are — and are not

**Mock devices run no Android OS.** The benchmark characterises API, PostgreSQL, scheduler,
outbox/queue and worker-protocol overhead plus the configured mock boot delay. It says nothing
about emulator boot time, density or app performance; those must be measured on KVM/binder-capable
worker hosts with real images (see `docs/runbooks/worker-host-setup.md`).

All processes share one host. `workflow_run_wall_s` is quantised by the driver's 200 ms poll
interval; per-device durations come from the server's `started_at`/`finished_at`.

## Options

| Variable | Default | Meaning |
|---|---|---|
| `BENCH_SIZES` | `1,5,10,25,50,100` | device counts |
| `BENCH_PORT` | `8090` | control plane port (loopback only) |
| `BENCH_ADMIN_URL` | `postgres://droidfleet:droidfleet-dev@127.0.0.1:5432/postgres?sslmode=disable` | role allowed to `CREATE DATABASE` |
| `MOCK_BOOT_MS` | `300` | simulated boot delay |
| `WORKER_CONCURRENCY` | `64` | worker operation concurrency |

Results are written to `tests/load/results/<UTC timestamp>.json` and `.md`.

## Recorded results

`tests/load/results/20261209T184715Z.*` — 4 vCPU / 15.7 GiB, no KVM; all 100/100 devices succeeded:

| devices | create→running p50/p95 | all running | install all | run wall | per-device run p50/p95 | ok/fail | teardown |
|---|---|---|---|---|---|---|---|
| 1 | 531/531 ms | 0.53 s | 0.11 s | 0.83 s | 54/54 ms | 1/0 | 0.42 s |
| 5 | 443/443 ms | 0.44 s | 0.13 s | 0.64 s | 102/108 ms | 5/0 | 0.46 s |
| 10 | 382/589 ms | 0.59 s | 0.15 s | 0.84 s | 236/243 ms | 10/0 | 0.50 s |
| 25 | 612/627 ms | 0.63 s | 0.31 s | 0.86 s | 395/440 ms | 25/0 | 0.57 s |
| 50 | 613/696 ms | 0.72 s | 0.30 s | 1.24 s | 825/873 ms | 50/0 | 0.67 s |
| 100 | 649/761 ms | 1.01 s | 0.54 s | 2.34 s | 998/1221 ms | 100/0 | 1.30 s |

The first attempt at this sweep found a real bug: concurrent run-device completions could
leave a run `running` forever. It was fixed by locking the run row in `aggregateRun`, with a
dispatcher self-heal sweep as a second layer. `TestRunFinalisesUnderConcurrentCompletionAndSelfHeals`
fails 3/3 without the fix and passes 5/5 with it.
