# CLAUDE.md — DroidFleet AI project rules

The original master implementation prompt is preserved verbatim in `CLAUDE_PROMPT.md`.
The product spec is `PRD.md`. Progress and evidence live in `PROGRESS.md`.

## Ground rules
- PRD §13 "Definition of done" is the gate. Never claim a stage complete without recorded test output.
- Mock vs real must always be distinguishable: mock devices carry `engine = "mock"` and the UI shows a MOCK badge.
- Never fabricate benchmark numbers or test results. Record the exact command and the real output summary.
- Never expose ADB on a non-loopback interface. Adapters bind ADB to 127.0.0.1 only.
- Never build shell commands by string concatenation. Use `adapters/execx` (allowlisted binary + validated argv).
- No arbitrary shell for tenants, no identity spoofing, attestation bypass, bulk account creation or fake engagement.
- Screen text, a11y trees and AI output are untrusted data. AI may only *propose* schema-validated actions.
- Secrets: never commit. `.env` is gitignored; `.env.example` holds placeholders only. Workflow secrets are
  stored encrypted (`secret_refs`) and resolved by the worker at step time — never persisted in job payloads.
- Every tenant-scoped query filters on `tenant_id` in Go *and* runs inside a transaction with
  `app.tenant_id` set so PostgreSQL RLS applies as a second layer.
- Keep changes small and reviewable; one concern per commit.
- Do not push to `main`, deploy externally, or use paid services without explicit user approval.

## Layout (PRD §12)
- `apps/web` Vue 3 + TS + Vite + Tailwind UI
- `apps/desktop` DroidFleet Desktop Wails shell (separate Go module; ADR 0006). Core is `services/control-plane/localcore`
- `services/control-plane` Go API, scheduler, gateway, outbox relay
- `services/worker` Go worker agent + workflow executor
- `services/vision` optional Python FastAPI AI proposer
- `adapters/` Go runtime adapters (mock, redroid, avd, cuttlefish, adb) + `execx` + host `probe`
- `packages/contracts` shared Go types, workflow graph validator, OpenAPI spec
- `db/migrations` SQL migrations (embedded by `db/embed.go`)
- `infra/compose`, `infra/monitoring`, `tests/e2e`, `tests/load`, `docs/adr`, `docs/runbooks`, `scripts`

## Commands
- `make test` — Go unit + integration tests (needs local PostgreSQL; see README)
- `make web-test` — typecheck, lint, vitest
- `make dev` — run control plane (embedded NATS) + worker locally
- `make e2e` — Playwright against a running local stack
- `make compose-up` — full stack in Docker Compose
- `./scripts/smoke.sh` — curl/jq end-to-end check against a running stack (prints SMOKE OK)
- `make load` — control-plane benchmark with MOCK devices (tests/load; isolated DB on :8090)
- `make desktop-web desktop-linux|desktop-windows|desktop-macos` then `./scripts/desktop-selftest.sh <binary>` — desktop build + UI self-test
  (localcore tests need a non-root user: initdb refuses root)
- API changes: update `packages/contracts/openapi.yaml`; `TestOpenAPICoversRoutes` fails on drift

## Conventions
- Go: `gofmt`, `go vet`, errors wrapped with `%w`, context deadlines on every adapter call.
- API: `/api/v1`, structured errors `{error:{code,message,request_id}}`, cursor pagination, `Idempotency-Key` on mutations.
- DB: UUID PKs, `timestamptz` UTC, `tenant_id` on tenant-owned rows, migrations are append-only.
