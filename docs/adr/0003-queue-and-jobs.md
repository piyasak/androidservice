# ADR 0003 — Queue, jobs, leases and the transactional outbox

Status: Accepted (S0).

## Decision
- PostgreSQL is the source of truth for asynchronous work (`operations` table). API mutations insert the
  operation and an `outbox` row in the same transaction and return `202 {operation_id}`.
- An outbox relay publishes rows to NATS JetStream (`DF_JOBS` stream, subject `df.jobs.<worker_id>`) with
  `Nats-Msg-Id = outbox.id` so JetStream de-duplicates re-publication after a crash.
- NATS messages are *wake-up hints*. Workers claim work over the authenticated worker API using
  `FOR UPDATE SKIP LOCKED`; a claim increments a fencing token and sets a lease. Completion must present the
  current fencing token; stale completions are rejected (409). Duplicate delivery therefore cannot run an operation
  twice concurrently. Workers also poll every few seconds, so NATS outages degrade latency, not correctness.
- Lease expiry: idempotent operations (device lifecycle) are re-queued up to `max_attempts`; non-idempotent
  operations (workflow executions with unsafe steps) are marked `needs_reconciliation` and raise an alert.
  No exactly-once claim is made.
- Device leases (`device_leases`) give a workflow run exclusive use of a device, with a fencing token, and are
  released on completion/cancel/expiry.
- Local development may run NATS embedded in the control plane (`NATS_URL=embedded`); Compose runs `nats:2.10`.
