# DroidFleet AI

Self-hosted Android device fleet with **authorized** workflow automation. A Go control plane
schedules devices onto worker hosts, runs versioned workflow graphs on them, and lets authorized
users watch and control screens live. A Vue 3 UI covers the whole flow.

> **Status: pre-release (v0.5.0).** The full product runs end to end against the **mock engine**,
> which simulates devices and a synthetic test app. **No real Android emulator has run in this
> repository's test environment**: the development host has no KVM and no binder. The Redroid and
> ADB adapters are implemented and contract-tested with fake binaries only. See
> [Supported adapters](#supported-adapters) and [PROGRESS.md](PROGRESS.md).

This project does **not** provide, and refuses to add, identity spoofing, device-fingerprint or
attestation bypass, bulk account registration, fake engagement, or automation of apps you are not
authorized to test.

## Contents
- [Quick start (local)](#quick-start-local)
- [Quick start (Docker Compose)](#quick-start-docker-compose)
- [Desktop app (preview)](#desktop-app-preview)
- [Demo workflow](#demo-workflow)
- [Supported adapters](#supported-adapters)
- [Architecture](#architecture)
- [API](#api)
- [Testing](#testing)
- [Benchmark status](#benchmark-status)
- [Security model and limitations](#security-model-and-limitations)
- [Licensing and entitlements](#licensing-and-entitlements)
- [Repository layout](#repository-layout)

## Quick start (local)

Prerequisites: Go 1.26, Node 22, PostgreSQL 16, `curl`, `jq`, `openssl`.

```bash
# 1. Database (role must NOT be superuser/BYPASSRLS so row-level security applies)
sudo -u postgres psql -c "CREATE ROLE droidfleet LOGIN PASSWORD 'choose-a-password' NOBYPASSRLS"
sudo -u postgres psql -c "CREATE DATABASE droidfleet OWNER droidfleet"

# 2. Configuration: writes .env with random secrets (refuses to overwrite); then set DATABASE_URL
make env

# 3. Build control plane, worker, licensectl and the web UI
make build

# 4. Run control plane (embedded NATS JetStream) + one mock worker
make dev
```

Open http://127.0.0.1:8080 and sign in as one of the seeded demo users. The password is
`DEMO_PASSWORD` from `.env`:

| user | role |
|---|---|
| owner@demo.local | owner |
| admin@demo.local | admin |
| operator@demo.local | operator |
| viewer@demo.local | viewer (read-only) |
| auditor@demo.local | auditor (read + audit log) |
| owner@acme.local | owner of a second tenant (isolation demo) |

Demo seeding (`SEED_DEMO=true`) is for development only. Disable it in production.

Run `./scripts/smoke.sh` against the running stack for a scripted end-to-end check. It prints
`SMOKE OK`.

For UI development with hot reload: `cd apps/web && npm ci && npm run dev`. This serves on :5173
and proxies `/api` to :8080.

## Quick start (Docker Compose)

```bash
make env                         # also fill POSTGRES_PASSWORD / DF_APP_PASSWORD / GRAFANA_ADMIN_PASSWORD
make compose-up                  # postgres, nats, controlplane (:8080 on 127.0.0.1), worker-mock
docker compose -f infra/compose/docker-compose.yml --env-file .env --profile monitoring up -d  # + Prometheus/Grafana
docker compose -f infra/compose/docker-compose.yml --env-file .env --profile ai up -d          # + optional vision proposer
```

Compose creates the application role `droidfleet` as NOBYPASSRLS (`infra/compose/postgres-init.sh`).
Every published port binds to 127.0.0.1. Behind a TLS-intercepting proxy,
copy its CA to `infra/compose/extra-ca.pem` (gitignored) and set `EXTRA_CA_FILE=./extra-ca.pem` so image
builds trust it. The file must be inside the repository: Compose builds through Buildx Bake, which
refuses to read files outside the project.

## Desktop app (preview)
DroidFleet Desktop ([ADR 0006](docs/adr/0006-desktop-application.md)) runs the whole product on one
machine. Targets are macOS 13+ on Apple Silicon and Windows 10/11 x64, with 16 GB RAM minimum.

**Status: real Android (Android Emulator, Android 15 Google Play image) runs on Apple Silicon Macs (phase
2a). The Windows code is written (phase 2b: x86_64 image, WHPX/AEHD check) but has not yet been run on a
Windows PC; until then treat real Android on Windows as untested.**

One process holds:
- the Wails window;
- an app-private PostgreSQL 16, downloaded on first launch from Maven Central (zonky embedded binaries),
  listening on 127.0.0.1 only, with no Unix socket;
- the control plane in local mode, with the in-memory bus;
- the worker, connected over an in-memory transport.

The UI is served in-process through the webview asset server, and no port is opened for it. There is one
implicit owner and no login screen. Data is kept in `~/Library/Application Support/DroidFleet` on macOS
and `%AppData%\DroidFleet` on Windows.

Builds are from source for now: CI keeps test reports, not the app, and signed builds are phase 4.
Run the app as your normal user, not as root or with `sudo`.

### Run on macOS (Apple Silicon, macOS 13+)
Prerequisites: Xcode command line tools, Go 1.26, Node 22 and git. The first launch also needs internet
access, to download PostgreSQL (about 15 MB) once.

```bash
xcode-select --install
brew install go node@22 git
git clone https://github.com/piyasak/androidservice.git && cd androidservice
make desktop-web          # build the web UI into apps/desktop/frontend/dist
make desktop-macos        # builds apps/desktop/build/DroidFleet.app (unsigned)
open apps/desktop/build/DroidFleet.app
```

- **First launch** shows a short splash while PostgreSQL is downloaded and initialised; later launches are
  faster.
- **Android setup** opens on first launch. It lists what will be downloaded from Google (about 2.2 GB:
  platform-tools, the emulator and the Android 15 Google Play image), shows each Google licence in full,
  and installs into `~/Library/Android/sdk` (or `$ANDROID_SDK_ROOT`) once you tick and accept them. No
  Terminal, Java or sdkmanager is needed. "Skip for now" keeps simulated devices only; Settings → Real
  Android opens setup again. An SDK you already installed with sdkmanager is used as is.
- **The app opens** on Overview, with no login. Create a device under **Devices → New device** (image
  `android-15-google-play-arm64` for real Android), then use **Live → Take control** on it.
- **Logs** are in `~/Library/Application Support/DroidFleet/logs/`.
- **An app you built on your own Mac** opens normally. A copied or downloaded unsigned build needs
  right-click → Open the first time.

### Run on Windows (10/11 x64)
Prerequisites: Go 1.26, Node 22, Git, and the Microsoft Edge WebView2 Runtime. WebView2 is built into
Windows 11 and most up-to-date Windows 10 PCs. No C compiler is needed. The first launch also needs
internet access, to download PostgreSQL once. Windows has no `make`, so these are the Makefile's steps in
PowerShell:

```powershell
winget install GoLang.Go
winget install OpenJS.NodeJS.LTS   # then check node -v shows v22; install Node 22 if the LTS is newer
winget install Git.Git            # then open a new PowerShell window so the tools are on PATH
git clone https://github.com/piyasak/androidservice.git
cd androidservice
cd apps\web; npm ci --no-audit --no-fund; npm run build; cd ..\..
Copy-Item -Recurse -Force apps\web\dist\* apps\desktop\frontend\dist\
cd apps\desktop; $env:CGO_ENABLED = "0"; go build -tags desktop,production -trimpath -ldflags "-s -w -H windowsgui" -o build\droidfleet-desktop.exe .; cd ..\..
.\apps\desktop\build\droidfleet-desktop.exe
```

- **Real Android (untested on a real PC yet):** first launch offers Android setup, which installs into
  `%LOCALAPPDATA%\Android\Sdk` (2.2 GB download). The PC needs virtualization enabled in firmware and
  *Windows Hypervisor Platform* turned on (Windows Features, then restart), or the Android Emulator
  hypervisor driver (AEHD). The setup screen says which is missing.
- **Logs** are in `%AppData%\DroidFleet\logs\desktop.log`.
- **Closing the window** stops the app's PostgreSQL. A kill-on-close Job Object also stops it if the app
  crashes or is ended in Task Manager.
- **The app and PostgreSQL listen only on `127.0.0.1`.** If a firewall prompt appears, Cancel is fine.
- **An `.exe` you built yourself** runs without a SmartScreen warning. One built elsewhere is unsigned
  and shows a warning: choose More info → Run anyway. `make desktop-windows` cross-compiles the same
  `.exe` from macOS or Linux.

### Self-test
This launches the app on a fresh data directory and runs the 8 in-page checks CI uses. It writes a JSON
report and exits non-zero on failure. On Windows, run it from Git Bash.

```bash
./scripts/desktop-selftest.sh apps/desktop/build/DroidFleet.app/Contents/MacOS/DroidFleet "$PWD/selftest.json"   # macOS
./scripts/desktop-selftest.sh apps/desktop/build/droidfleet-desktop.exe "$PWD/selftest.json"                      # Windows
make desktop-linux && make desktop-selftest   # Linux: dev/CI build only (needs libwebkit2gtk-4.1-dev), runs under Xvfb
```

The `Desktop` CI workflow builds the app and runs the self-test on GitHub's macOS (Apple Silicon),
Windows and Linux runners. These are virtual machines, not real hardware. Signing and notarization are
phase 4 and need owner approval.

## Demo workflow

The seeded workflow **"Synthetic login and add items"** runs against the built-in synthetic test
app (`com.droidfleet.synthetic`) on mock devices:

`device_start → stop_app (fresh state) → open_app → tap/type username → type_secret password →
Sign in → wait_for home → reset → loop ×3 add → assert "Items: 3" → screenshot → report`

1. **Devices → Create**: pick profile `phone-small` and image `mock-android-14-x86_64`, give it a
   label such as `pool=qa`, and tick *start*. The device is placed on the mock worker and shows a **MOCK** badge.
2. **Device → Apps**: install *DroidFleet Synthetic Test App*. The workflow fails with
   `package ... not installed` until you do, just as a real device would.
3. **Workflows → Synthetic login and add items → Run**: target the device or the label `pool=qa`
   and set the `username` input.
4. **Runs → (run)**: per-device step results, the screenshot artifact (served via a short-lived signed URL)
   and the correlation id. The password comes from the encrypted secret `synthetic-app-password`.
   It is resolved by the worker at step time and never appears in run data or logs.
5. **Device → Live**: in control mode you can tap, type and use keys. The recorder turns a session into a
   draft workflow you can edit in **Workflow Studio**.

## Supported adapters

| Engine | Status | Notes |
|---|---|---|
| `mock` | **Functional, fully tested** | In-process simulated devices plus the synthetic app. Used by all tests, E2E and the benchmark. Marked `engine=mock`, `is_mock=true` and a MOCK badge. |
| `redroid` | Implemented; **contract-tested with fake docker/adb only** | Docker + binder on Linux. ADB published on 127.0.0.1 only. Shares the host kernel and needs `--privileged`, so it is **not** a hostile multi-tenant boundary: dedicate hosts per tenant. Never run against a real image here. |
| `adb` | Implemented; **contract-tested only** | Physical devices explicitly listed in `ADB_ALLOWED_SERIALS`. No remote create or power. |
| `cuttlefish` | Probe-only | Reports KVM/`launch_cvd` prerequisites; lifecycle calls return explicit `unsupported`. |
| `avd` | Probe-only | Intended for native ARM64 emulator on Apple Silicon; lifecycle calls return `unsupported`. |

Workers probe their host at enrollment and report capabilities with reasons (for example
`binder=absent`). The scheduler only places devices where an engine is supported and capacity
admits them. Device creation fails with `unsupported_or_no_capacity`, which lists every worker and
the reason it was rejected; nothing is silently faked. `scripts/host-probe.sh` prints the same
facts for a host. To enable KVM or binder on a worker host, see
[docs/runbooks/worker-host-setup.md](docs/runbooks/worker-host-setup.md). Those steps need
administrator approval.

## Architecture

- **Control plane** (`services/control-plane`): REST API, auth/RBAC, scheduler and placement, run
  dispatcher, reconciler, cron scheduler, transactional outbox → NATS JetStream, streaming gateway,
  Prometheus metrics. PostgreSQL holds all state. Every tenant query filters `tenant_id` in Go
  **and** runs with `app.tenant_id` set, so row-level security applies as a second layer.
- **Worker** (`services/worker`): enrolls with a single-use token, heartbeats capabilities, inventory
  and resources, and long-poll claims operations. Each claimed operation carries a lease and a
  fencing token: stale tokens are rejected, idempotent operations are requeued on lease expiry, and
  non-idempotent runs become `needs_reconciliation`. The worker also executes workflow graphs and
  relays screen frames over a WebSocket link.
- **Web** (`apps/web`): Vue 3, TypeScript, Vite, Tailwind, Pinia and Vue Flow.
- **Vision** (`services/vision`, optional): FastAPI service that turns an accessibility tree plus a goal into
  *proposed* actions. The control plane validates each proposal against the action schema and
  policy, and a human approves before anything executes.

ADRs: [docs/adr](docs/adr). Threat model: [docs/threat-model.md](docs/threat-model.md).

## API

- OpenAPI 3.1: [packages/contracts/openapi.yaml](packages/contracts/openapi.yaml). It covers all 97
  routed operations; `TestOpenAPICoversRoutes` fails if the router and the spec drift.
- Base path `/api/v1`; bearer token from `POST /api/v1/auth/login`.
- Errors: `{"error":{"code","message","details","request_id"}}`. Lists: `{"items","next_cursor"}`.
- Mutations accept `Idempotency-Key`. Long-running actions return `202` + `operation_id`.

```bash
TOKEN=$(curl -s localhost:8080/api/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@demo.local","password":"'"$DEMO_PASSWORD"'"}' | jq -r .access_token)
curl -s localhost:8080/api/v1/devices -H "Authorization: Bearer $TOKEN" | jq '.items[] | {name,state,engine}'
```

## Testing

| Command | What it runs |
|---|---|
| `make test` | Go unit + integration tests. Integration tests need PostgreSQL via `TEST_DATABASE_URL`; they recreate the schema of that database. |
| `make test-race` | Same with `-race`. |
| `make web-test` | `vue-tsc` typecheck, ESLint (zero warnings), Vitest. |
| `make e2e` | Playwright against a running stack (`BASE_URL`, `DEMO_PASSWORD`). |
| `./scripts/smoke.sh` | curl/jq end-to-end smoke against a running stack. |
| `make load` | Control-plane benchmark with mock devices (see below). |
| `cd services/vision && .venv/bin/pytest` | Vision proposer tests. |

CI (`.github/workflows/ci.yml`) runs all of these on every pull request and on pushes to `main`:
Go vet/build/race tests against PostgreSQL (as a non-superuser role so RLS is really exercised), the
web checks and build, the vision tests, OpenAPI and promtool validation, and the Compose stack with
the smoke test and Playwright (mock engine).

Recorded results with exact commands are in [PROGRESS.md](PROGRESS.md).

## Benchmark status

`make load` runs 1/5/10/25/50/100 **mock** devices on an isolated control plane. In the recorded
run (4 vCPU, no KVM), 100/100 devices completed the demo workflow, and create→running p95 was
761 ms at 100 devices. Details are in [tests/load/README.md](tests/load/README.md).

**These figures measure control-plane overhead only.** No real emulator density, boot time or
72-hour soak has been measured. The PRD targets (100 concurrent devices for 72 h, p95 startup ≤ 60 s,
≥ 98 % success) remain **unverified** until a KVM/binder host is available. Do not advertise
real-device capacity from these numbers.

## Security model and limitations

What is implemented and tested:
- Tenant isolation: API-level `tenant_id` filters plus PostgreSQL RLS (`FORCE ROW LEVEL SECURITY`).
  Integration tests cover cross-tenant API, worker-operation, artifact and streaming access.
- RBAC with five roles. Destructive actions need a typed confirmation, and auditable actions write to an
  append-only audit log.
- Workers: single-use expiring enrollment tokens, revocable credentials, fencing tokens and leases.
- Streaming: short-lived single-use tickets; view and control are separate permissions; input is
  validated and rate-limited.
- Secrets: AES-GCM encrypted at rest and resolved per step by the worker. Values are never stored
  in run payloads or returned by the API.
- Host commands go through an allowlisted exec wrapper (`adapters/execx`); there is no shell string
  building and no arbitrary shell for tenants. ADB binds to 127.0.0.1 only.
- HTTP integrations are SSRF-checked (private ranges blocked unless explicitly allowed).
- Screen text, accessibility trees and AI output are treated as untrusted; AI only proposes
  schema-validated actions.

Known limitations (tracked in [PROGRESS.md](PROGRESS.md)):
- Redroid is a kernel-sharing container and is **not** a hostile multi-tenant boundary.
- The streaming transport is JPEG over WebSocket (no WebRTC). Latency has only been measured for mock devices.
- Single control-plane instance; no HA. Embedded NATS is single-node.
- TLS termination is expected at a reverse proxy (not built in).
- Dependencies are scanned in CI (`.github/workflows/security.yml`: govulncheck, npm audit and
  signatures, pip-audit) on every PR and weekly, and Dependabot proposes updates. No SBOM or external
  penetration test exists yet.
- Local auth has no MFA. Use `AUTH_MODE=supabase` (or put an IdP in front) for stronger auth. Supabase mode
  (sign-in page, JWKS verification, invite-only linking) is tested with a local stand-in for Supabase Auth,
  and an owner sign-in by emailed link was checked once against a live project. Setup: [install runbook](docs/runbooks/install.md#supabase-optional-authentication-and-managed-postgresql).
- Login rate limiting is in-process per instance.
- Desktop app (phase 1): mock engine only. The secrets file is protected by file permissions only;
  moving it into Keychain or DPAPI is required before release. Builds are unsigned. Embedded PostgreSQL
  binaries are fetched from Maven Central on first launch and are checked against the published SHA-256
  when one is available.

## Licensing and entitlements

Plans are enforced server-side. Without an entitlement a tenant gets **Community** limits
(10 devices, 2 concurrent run-devices, 2 workers). Entitlements are Ed25519-signed and verified
offline against `ENTITLEMENT_PUBLIC_KEYS`:

```bash
./bin/licensectl keygen -id prod-2026 -out ./keys      # keep the private key offline
./bin/licensectl sign -key ./keys/prod-2026.key -id prod-2026 -tenant <tenant-uuid> -plan team -devices 50 -runs 10 -workers 5 -days 365 > ent.json
```

The tenant owner uploads `ent.json` under **Usage → Entitlements**. No payment provider is
integrated, so no billing is claimed.

Android images: no Google Play/GMS images are bundled or assumed redistributable. An image must be
marked license-reviewed and approved before devices can use it.

## Repository layout

```
apps/web                 Vue 3 UI
apps/desktop             DroidFleet Desktop (Wails shell; separate Go module)
services/control-plane   Go API, scheduler, gateway, outbox relay (+ cmd/licensectl, localcore = desktop core)
services/worker          Go worker agent + workflow executor
services/vision          optional FastAPI AI proposer
adapters/                runtime adapters (mock, redroid, adb, avd, cuttlefish), execx, adbx
packages/contracts       shared types, workflow graph validator, OpenAPI spec
db/migrations            SQL migrations (embedded)
infra/compose            Docker Compose stack;  infra/docker: Dockerfiles
infra/monitoring         Prometheus rules, Grafana dashboards
tests/e2e                Playwright;  tests/load: benchmark
docs/adr, docs/runbooks  decisions and operations
scripts                  env generation, dev runner, smoke test, host probe
```
