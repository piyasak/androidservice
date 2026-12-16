# PROGRESS — DroidFleet AI

Last updated: 2026-12-11. `main` is at `8bb4c15` (PRs #1, #2, #14, #15 and #16 merged). Supabase auth work is on
branch `claude/awesome-lovelace-o2bic6`, not merged (see "Supabase authentication and database").
The gate is PRD §13 "Definition of done". Each line below records what was actually run and what it
actually returned. Nothing here was extrapolated from mock results to real hardware.

## Summary

| Stage | Scope (PRD §11) | Status |
|---|---|---|
| S0 | ADRs, threat model, host probe, repo, local Compose | **Done** |
| S1 | Mock fleet end to end, auth, DB, worker protocol, UI | **Done** (mock engine) |
| S2 | Real adapter + live control on one supported host | **Blocked on hardware**: the Redroid/ADB adapters are implemented and contract-tested with fake binaries; no KVM or binder host is available |
| S3 | Recorder, editor, executor, synthetic app tests | **Done** (mock engine) |
| S4 | Multi-node, monitoring, capacity benchmark, failure recovery | **Partial**: monitoring verified live; recovery tested; benchmark is control-plane-only (mock); multiple workers tested in-process on one host, never across machines |
| S5 | Tenant security, licensing, install docs, paid pilot | **Done except the paid pilot** (a business activity, not code) |
| S6 | Optional AI, extra adapters, cloud billing | **Partial**: AI proposer with policy and approval is done; AVD/Cuttlefish are probe-only; no payment provider (none was approved) |
| Desktop P1 | ADR 0006 phase 1: Wails shell, one-process core, embedded PostgreSQL, local mode, mock engine | **Implemented, awaiting owner review against G1**. Verified on Linux here, and in CI on macOS Apple Silicon and Windows x64 runners: core test, build, UI self-test and idle memory all pass (see below). No Android runs yet |

Release readiness: **suitable for a mock-engine evaluation or demo and for a first real-hardware
trial. Not production-ready.** See "Blockers and risks".

## Repository and CI status (2026-12-10)

| Item | State |
|---|---|
| PR #1: platform S0–S6, CI pipeline (`.github/workflows/ci.yml`) | Merged into `main` as `9824f96` (merge commit), pinned to head `5806339` after all 5 CI jobs passed |
| PR #2: dependency scanning, Dependabot, ADR 0006 | Merged into `main` as `69d19ba` (merge commit), pinned to head `8a9f508` after all 9 checks passed |
| PR #14: PROGRESS status update | Merged into `main` as `27c4f25` (merge commit), pinned to head `0dff38a` after all 9 checks passed |
| PR #15: ADR 0006 owner decisions and desktop phase 1 | Merged into `main` as `1d1f2f0` (merge commit), pinned to head `c534dcb` after all 12 checks passed |
| PR #16: README desktop run steps, PROGRESS update | Merged into `main` as `8bb4c15` (merge commit), pinned to head `b16fc30` after all 12 checks passed |
| CI on `c534dcb` (GitHub Actions) | **12/12 success**: Go (vet, unit + PostgreSQL integration, race); Web (typecheck, lint, unit, build); Vision (pytest); OpenAPI + Prometheus config; Compose stack (smoke + Playwright, mock engine); Go (govulncheck); npm audit (apps/web); npm audit (tests/e2e); pip-audit (services/vision); Desktop (macOS Apple Silicon); Desktop (Windows x64); Desktop (Linux x64, dev only) |
| Desktop workflow (`.github/workflows/desktop.yml`) | Runs on every PR and on push to `main`. On each OS: the core test, a build, the UI self-test in the real webview, and idle memory. On Windows it also checks that PostgreSQL stops after a normal quit and after a forced kill. The PostgreSQL archive is cached (`DROIDFLEET_PG_CACHE`) because Maven Central sometimes refuses runners |
| Dependency scanning (`.github/workflows/security.yml`) | Runs on every PR, on push to `main`, weekly (Mon 03:17 UTC) and on demand. Locally: `npm audit` reports 0 vulnerabilities in `apps/web` and `tests/e2e`; `pip-audit` is clean. `govulncheck` and `npm audit signatures` were not run locally (the sandbox cannot reach vuln.go.dev or the sigstore TUF CDN); they pass in CI. `npm audit signatures` runs with npm 11.21.3, pinned, because npm 10 rejects keyless provenance (EMISSINGSIGNATUREKEY) |
| Fixes from the first scan | `apps/web`: vitest → 5.1.2 plus scoped `js-beautify` overrides (8 dev-only advisories cleared; web tests still 24/24). `services/vision`: pytest → 9.0.3 for PYSEC-2026-1845 (vision tests still 6/6) |
| Dependabot (`.github/dependabot.yml`) | Weekly updates for gomod, npm (`apps/web`, `tests/e2e`), pip, GitHub Actions and Docker; minor and patch updates grouped |
| ADR 0006, DroidFleet Desktop (macOS + Windows, official Android Emulator) | **Proposed**, with owner decisions recorded: Apple Silicon only, 16 GB minimum, no team mode in v1. **Phase 1 is implemented and merged** on the owner's instruction (see below). Still open: §7 Q3 (Linux desktop), §7 Q4 (distribution channel), the §9 gate conditions (G0–G4), and the owner's review of phase 1 against G1 |
| Remote branch `claude/awesome-lovelace-o2bic6` | Fast-forwarded to `main` after PR #15 and reused for this update. This session's proxy refuses branch deletion through both the API (403) and `git push --delete`, so the owner deletes it from the PR page after the last merge |

## Supabase authentication and database (2026-12-11, on branch, not merged)
Owner request: move authentication and the database to Supabase, on the free plan, with the security concerns
addressed. Project setup was done through the Supabase MCP. Code changes are one commit each:

| Item | What was done and checked |
|---|---|
| Supabase project | New free-plan project (ap-southeast-1, PostgreSQL 17.12). A second free project was paused at the owner's request (free plan: 2 active projects) |
| Finding: `postgres` has `BYPASSRLS` | Queried `pg_roles`: Supabase's `postgres` role has `rolbypassrls = true`, so it would silently skip every RLS policy |
| Dedicated role and schema | Migration `droidfleet_app_role_and_schema`: role `droidfleet` (NOSUPERUSER, NOBYPASSRLS, NOCREATEDB, NOCREATEROLE), private schema `droidfleet`, no access for `anon` / `authenticated` / `service_role` (not exposed through the Data API). Checked with `pg_roles` and `has_schema_privilege`. The role password is set by the owner in the dashboard; it was never in chat or the repo |
| App migration on PG 17 | `0001_init.sql` dry-run on the project inside `BEGIN … ROLLBACK`: 31 tables, forced RLS on all 28 tenant tables; afterwards the trial schema did not exist |
| Security advisor | `get_advisors(security)`: no findings |
| `c746f5c` DB role guard | `dbx.Open` refuses a superuser or `BYPASSRLS` role (`ErrUnsafeRole`). Tested here with a BYPASSRLS role; CI sets `TEST_UNSAFE_DATABASE_URL` to its superuser |
| `d5ce8c6` JWKS verification | ES256 / RS256 (≥ 2048 bits) / EdDSA from `<SUPABASE_URL>/auth/v1/.well-known/jwks.json`, cached, unknown-kid refetch limited to one per 30 s, last good set kept up to 1 h during an outage. Checks `iss`, `aud`, `role=authenticated`, `exp`, `iat`; refuses anon/service_role keys, anonymous sign-ins, `alg=none`, alg/key mismatches and HS256 unless the legacy secret is set. 17 rejection cases tested; removing the role check makes 4 of them fail |
| `e93fa69` invite-only linking | First sign-in claims an invited (has a membership), enabled, unlinked user whose address Supabase Auth's `/auth/v1/user` reports as confirmed and whose id matches `sub`. Audited `auth.supabase_link`. Never creates users or memberships. Integration test with a stand-in for Supabase Auth: uninvited, unconfirmed, id mismatch, second claimant, removed membership and disabled user are all refused. Removing the confirmation or id check makes it fail |
| `169d243` first-owner bootstrap | `controlplane -bootstrap-owner EMAIL -tenant-name … -tenant-slug …`, one-time, new account only, password from stdin in local mode. Tested in both modes and with the real binary against a fresh database |
| `cd457e6` web sign-in | Password or emailed sign-in link (PKCE) through `@supabase/auth-js`, loaded only in supabase mode. `/auth/config` adds the URL and publishable key; CSP `connect-src` allows the Supabase origin only in that mode. Checked in Chromium against the control plane and a stand-in for Supabase Auth: uninvited refused with advice, wrong password, link request, owner sign-in, reload, sign-out; local mode unchanged. Web: typecheck, lint, 31/31 unit tests |
| Live run (2026-12-11, owner's Mac, macOS arm64, Go 1.27.5, Node 24.13) | `make build`; control plane alone with `AUTH_MODE=supabase`, `SEED_DEMO=false`, `DATABASE_URL` = session pooler (port 5432) as `droidfleet.<project-ref>`. `-bootstrap-owner` applied `0001_init.sql` in schema `droidfleet` and created the tenant and owner (exit 0). The owner signed in with "Email me a sign-in link"; `audit_events` then held `tenant.bootstrap` and `auth.supabase_link`, and the owner row had `external_id` set. Against the running server: no token, a garbage bearer, `alg=none`, a forged HS256 token and a token with the project's real ES256 `kid` but a bogus signature all got `401 unauthenticated` on `/me`, `/devices` and `/workers`; `POST /auth/login` got `400 auth_mode`. Control-plane log: no errors. Owner attempts to use the `postgres` login were declined in favour of `droidfleet` |
| Not yet done | `npm audit signatures` for `@supabase/auth-js` (CI runs it). Supabase-mode invites of a second user and MFA not tried live |

Gate run on the same Mac (2026-12-11), against a throwaway PostgreSQL 16 on 127.0.0.1:5433 as a NOSUPERUSER NOBYPASSRLS role, never the Supabase database:
- `make test`: first run failed in `adapters/redroid` (2 tests). The contract tests assumed a Linux x86_64 host; on macOS the adapter correctly reports "redroid requires a Linux host kernel". Fixed by letting tests set the host OS (`Options.GOOS`) and use the host ABI; added `TestProbeRejectsNonLinuxHost`. Rerun: all 15 packages `ok`, exit 0.
- `make web-test`: exit 0, 9 files / 31 tests passed.
- Separate local-auth demo stack on 127.0.0.1:8090 with one mock worker: `./scripts/smoke.sh` printed `SMOKE OK` (device `engine:"mock"`, `is_mock:true`, seeded workflow 16 steps succeeded, viewer stop refused).
- `make e2e BASE_URL=http://127.0.0.1:8090`: 7 passed (10.2s) after `npx playwright install chromium` (the browser was missing on this Mac).

## Desktop app, ADR 0006 phase 2a: real Android on the owner's Mac (2026-12-11, on branch)
Real Android 15 (Play Store image, arm64) runs through the new `avd` adapter on the owner's M3 Max (36 GB).
Real emulator, through the adapter: cold boot 16.5 s; snapshot start n=20 p50 3.1 s, p95 3.2 s, max 4.1 s;
screenshot 1080×2400; UI tree 34 nodes; all emulator sockets on loopback. Details and what is not done yet:
[ADR 0006 §10](docs/adr/0006-desktop-application.md). Contract tests: `go test ./adapters/avd` (4 tests).
The desktop app now offers real Android: through its own API a real device was created and cold-booted in
17.6 s, streamed live frames, and restarted from its snapshot in 3.3 s. Full `make test` passes (17 packages);
desktop self-test 8/8.

Templates, clones and reset (2026-12-12): with a real emulator through the desktop API
(`AVD_INTEGRATION=1 go test -run TestDesktopCoreRealTemplate ./services/control-plane/localcore`, PASS 40.6 s),
a golden device cold-booted in 16.6 s, became a template in 0.2 s, was cloned in 3.9 s, started in 3.3 s and
was reset to its template in 5.3 s. Through the adapter alone: clone 4.7 s using 18 MB of disk (copy-on-write)
and loading the quick-boot snapshot, reset 8.7 s. A device signed into an account cannot become a template
(PRD F11). Full `make test` passes; `make web-test` 31/31; desktop self-test 8/8 (rebuilt app).

First-launch Android setup (2026-12-14): the desktop app downloads and installs the Android SDK packages
itself after the owner accepts Google's licences on screen, with no Terminal or Java. Real run into an empty
folder: 2.12 GB in 1 min 41 s; an emulator from it booted with a working UI tree. `go test ./adapters/avd/sdksetup`
(fake repository: plan, acceptance, tampered archive, URL and zip/symlink escapes, package.xml layout);
`TestDesktopCoreAndroidSetup` (routes, refusal without acceptance, install, worker sees real Android without a
restart); the setup screen clicked through with Playwright; desktop self-test 9/9 with and without an SDK.
Full `make test` passes (18 packages); `make web-test` 33/33. Details: [ADR 0006 §10](docs/adr/0006-desktop-application.md).

Windows (ADR 0006 phase 2b, 2026-12-15): real Android 15 (x86_64, Google Play) runs on a hosted Windows
runner, which offers WHPX. Manual CI job run 49452611620 passed: DroidFleet's installer 2.12 GB in 32 s, cold
boot 1 min 49 s (no GPU, software rendering), UI tree 33 nodes, snapshot starts 2.5–3.8 s (n=3), template,
clone (42.3 s, plain copy) and reset (44.4 s) with clone starts of 2.4–2.5 s. Three Windows bugs found there and
fixed with tests (stop waited for the launcher instead of the VM; deleting while Windows still held a file; a
flaky UI dump right after boot, also seen on the Mac). Not yet run on the owner's Windows PC.

Fresh on every start (2026-12-15): a clone can be made "fresh on every start" (clone dialog option; API
`fresh_start` on `POST /devices/clone`, kept across reset). It starts from its snapshot every time with
`-no-snapshot-save`, so whatever was done on it is gone at the next start and its snapshot is never rewritten.
Real emulator on the owner's Mac (`AVD_INTEGRATION=1 go test -run TestAVDIntegrationFreshStart ./adapters/avd`,
3 of 3 runs PASS, about 70 s each): a file, a 200 MB file and a changed setting were all gone after each restart;
fresh starts 3.1–5.2 s, fresh stops 1.7–2.5 s (a normal stop, which saves, 4.1–5.1 s). Disk: the clone's
`userdata-qemu.img.qcow2` grew about 0.3 GB in the first fresh run (the 200 MB written plus Android's own
writes), then by 0–24 MB in runs 2 and 3; free disk fell by about 0.35 GB over three runs (two of the three
test runs; the third read −70 MB, which is noise from other activity on the Mac). The ~3.9 GB memory snapshot is
not rewritten.
**Bug found and fixed on the way:** the emulator silently skips its save on exit when it ran only a few seconds
(`Not saving state: emulator ran for just N ms`), which a 3 s snapshot start makes common. Before the fix, 3 of
4 short normal sessions lost their changes, and one clone's clean-up boot (which clears app data so sign-ins
are not copied) was not saved. Stop now saves through the console (`avd snapshot save default_boot`) before
quitting. A failed save fails a clone or reset. An ordinary stop still stops. Unit test
`TestFreshStartAndExplicitSave`; the existing real-emulator tests still pass (snapshot starts 3.1–4.1 s; clone
7.4 s, reset 13.2 s). Full Go suite passes; `make web-test` 33/33; the clone option and the device badge checked
in the real UI with Playwright against a local stack (mock engine).

First-run usability (2026-12-15): the desktop app's first run was captured screen by screen from a fresh data
folder and an empty SDK folder (33 screens, 10 findings). The two most serious are fixed. (1) Create device
preselected the real-Android image even when Android was not set up, so the first Create failed with a
placement error; it now preselects an image a worker can run, disables and labels the others, and links to
Android setup. (2) The desktop Overview showed server cards (Workers, Plan usage with a dead Details link); it
now shows a Get started list that ticks itself off. Checked in the real UI against the desktop core: with no SDK
the default Create made a running MOCK device with no error; with the owner's SDK, real Android stayed the
default. `make web-test` 37/37 (4 new); Playwright e2e 7/7 against a local server stack.

Hardware presets (2026-12-15): profiles can start from four built-in classes (entry, mid-range and flagship
phone; 10 inch tablet). A class describes hardware only: vCPUs, memory, data size, screen size and density.
It never names a make or model and carries no device identity. `GET /api/v1/hardware-presets` lists the
classes, and `POST /profiles` takes `preset` (migration 0002 records it). Each engine now reports what it
enforces (`honors`): avd and mock enforce cpu, ram, disk and display; redroid enforces cpu, ram and display
(docker `--cpus`/`--memory` and the redroid display boot arguments; `/data` is a host folder, so its size is
not limited). The desktop catalog seeds the classes for this computer's CPU only, so a Mac no longer lists
x86_64 profiles. Create device disables profiles no worker can run, says why, and defaults to the mid-range
phone. A device now takes its Android version from its image (first-run finding 4).
Evidence:
- Go suite (`go test -count=1 -p 1 ./...` against local PostgreSQL) passes, including the new tests
  `TestPresetsFitEngines`, `TestRedroidAppliesHardwarePresets` (4 presets mapped to docker argv by a fake
  docker), `TestHardwarePresetProfiles` and `TestDeviceTakesAndroidVersionFromImage`.
- `make web-test`: 41/41 tests pass (4 new).
- Real Android on an Apple Silicon Mac (avd, android-15 arm64) with the flagship class:
  - `wm size` 1440x3120, `wm density` 560
  - MemTotal 8129212 kB, `nproc` 6
  - `/data` 16G
  - Android 15
- Redroid was not booted here: it needs a Linux host.

Hardware templates (2026-12-15): profiles are now hardware templates the owner manages in the web UI and in
the desktop app (Catalog, first tab). A template can be:
- created from a preset or from scratch
- edited with `PATCH /profiles/{id}`; devices already made from it keep the hardware they were created with
- duplicated
- reset to its preset with `POST /profiles/{id}/reset`; the button shows only when the template differs from
  the preset
- made the default with `POST /profiles/{id}/default`; there is one default per workspace

How the default works:
- Create device preselects it, and an API call without `profile_id` uses it.
- Deleting the default hands the default back to the built-in mid-range phone.
- The desktop app starts with the mid-range phone as default.
- The desktop app seeds its built-in templates only once, so a template the owner deletes does not come back
  at the next start (migration 0003).

The template editor checks the values live against each engine on this computer (or the online workers).
Evidence:
- Go suite (`go test -count=1 -p 1 ./...` against local PostgreSQL): 19 packages pass. New
  `TestHardwareTemplates` covers:
  - edit, with the existing device unchanged
  - validation 422 and name clash 409
  - viewer 403 and other tenant 404
  - reset, and reset refused for a custom template
  - a single default, and a device without a template
  - handing the default back after a delete

  The desktop end-to-end test now checks the default template, a device created without a template, and that a
  deleted built-in template stays deleted across a restart.
- `make web-test`: 42/42 tests pass.
- Checked in the UI against the desktop core with the owner's Android SDK:
  - edit phone-mid
  - a 32 vCPU value flagged for both engines on this 14-core Mac
  - duplicate, set default, reset
  - Create device preselects the new default
  - no page errors, and no horizontal overflow at 400 px
- `make desktop-web desktop-macos`, then `./scripts/desktop-selftest.sh` on the built app: 9/9 steps passed,
  `ok: true`.

Template peripherals (2026-12-16): a template also describes what the device has and how its screen
behaves. It describes hardware only, never a make or model:
- back and front camera
- sensors
- GPS, battery, audio, hardware keyboard
- orientation
- navigation (gestures or 3 buttons)
- display cutout (none, notch, punch hole, corner)
- refresh rate (60/90/120 Hz)

The four presets carry their own peripherals (migration 0004; existing preset templates are backfilled).
`engine_defaults: true` leaves a template without peripherals. Each engine reports which ones it applies
(`honors`), and the template editor names the ones an engine here leaves out.

Checked on a real Android 15 emulator (arm64, the owner's SDK) with two templates that set opposite values:

| Peripheral | Result |
|---|---|
| refresh rate | 120 Hz and 60 Hz, from `dumpsys display` |
| navigation | `navbar.threebutton` / `navbar.gestural` overlay enabled |
| cutout | notch = the centred `tall` overlay (96×48 dp cutoutSpec) |
| cameras | back only → `Number of camera devices: 1`; none → 0 |
| sensors | sensors turned off disappear; the emulator still lists their uncalibrated variants |
| battery | off → `present: false` |
| keyboard | on → `qwerty`, off → `nokeys` |
| orientation | landscape → `ROTATION_90`, `-land-` config |
| GPS | off: the `gps` provider stays, so avd does not claim it |
| audio | off: the speaker stays, so avd does not claim it |

Bugs this check found, fixed in `b70dfb5`:
- "notch" had enabled the corner overlay.
- Landscape stayed portrait. The display now has to be fixed to the user rotation, because the launcher
  asks for portrait.

Redroid applies rotation, navigation and refresh rate (`androidboot.redroid_fps`). It was not booted here,
because it needs a Linux host.

Evidence:
- `go test ./adapters/...` passes, including the new `TestScreenBehaviourCommands`,
  `TestAVDAppliesPeripherals` and `TestRedroidAppliesPeripherals`.
- Against local PostgreSQL, `TestTemplatePeripherals` covers:
  - preset stored
  - 422
  - PATCH
  - device `requested_spec.hardware`
  - reset
  - `engine_defaults`
- `make web-test`: 43/43 tests pass.
- The avd tests take minutes, and time out, while a real emulator runs on the same host. Without one,
  `./adapters/avd` takes 28 s.

Runtime conditions (2026-12-16): a running device can be put in test conditions from the Conditions card on
Device detail, through `POST /devices/{id}/conditions`, or through the workflow steps `set_network`,
`set_battery`, `set_location` and `rotate`. The conditions are:
- network: normal, 4G, 3G, 2G or offline
- battery level and charging
- a GPS position
- portrait or landscape

Each engine lists what it can set (`conditions` in its capabilities):
- avd: all four
- redroid: battery and rotation (it has no emulator console)
- mock: records all four

The server refuses a condition the engine cannot set (422), and refuses a device that is not running (409).
Conditions end when the device stops or restarts: the adapters reset them at start, and the server clears
`devices.conditions` (migration 0005). Conditions a workflow step sets are not shown on Device detail.

Checked on a real Android 15 emulator through the API:

| Condition | Result |
|---|---|
| network edge | `emu network status`: 473600 bit/s, 80–400 ms latency |
| battery | `level: 12`, `AC powered: false`, `status: 3` |
| landscape | `-land-` config |
| offline | `airplane_mode_on` = 1 |
| location 48.8584, 2.2945 | with Maps asking for GPS, the gps provider's last location is `48.858400,2.294500` |
| after stop and start | airplane mode 0, battery back to 100 % on AC, network unlimited, `conditions` `{}` |

Evidence:
- `go test ./adapters/... ./packages/... ./services/worker/...` passes. The new tests are
  `TestConditionsValidate`, `TestConditionsMerge`, `TestApplyConditionsCommands`,
  `TestConditionsRecordedUntilStop`, `TestConditionSteps` and `TestConditionStepsReachTheAdapter`.
- Against local PostgreSQL, `TestDeviceConditions` covers:
  - 409 when the device is not running
  - 422 for bad values
  - 403 for a viewer
  - the merge
  - clearing on stop
- `make web-test` passes.

First-run UI fixes, round 3 (2026-12-16): the eight findings still open from the round-2 UI map.

| Finding | Fix |
|---|---|
| 3 | an empty Devices list says "No devices yet" with a Create device button; "No devices match" only with filters |
| 5 | Take snapshot says why it is off (a secret was typed, not stopped, Redroid) |
| 6 | the Run dialog picks the only device, and Start run says why it is off |
| 7 | the Live tab starts watching by itself; transport details moved to a tooltip |
| 8 | Android setup opens by itself only once, then shows as a banner on Devices; licences fold and can be accepted once opened; the SDK path uses `~` |
| 9 | info toasts clear when the page changes |
| 10 | the menu shows the day-one pages first and the rest under "More"; Catalog shows whether each image runs here; Schedules picks a repeat and time; run steps say what happened |
| — | Overview says "No device has started yet" instead of "slowest — · 0 starts" |

Evidence:
- `make web-test`: 48/48 tests pass.
- `make desktop-web desktop-macos`, then `./scripts/desktop-selftest.sh` on the built app: `ok: true`, 9/9
  steps. The binary is now `Contents/MacOS/DroidFleet`.

## Desktop app, ADR 0006 phase 1 (2026-12-10)
Implemented on the owner's instruction before the §9 gate conditions were set. Phase 1 is mock-only: these
results say nothing about Android Emulator performance.

**Here: Linux x86_64 container, WebKitGTK 2.52 under Xvfb, run as an unprivileged user.** Linux is a
dev/CI build, not a v1 platform.

| Command | Result |
|---|---|
| `go test -race -count=1 -v ./services/control-plane/localcore/`, run as a non-root user (initdb refuses root) | **5 PASS** (`TestDesktopCoreEndToEnd` 25.3 s, `TestStartRequiresDataDir`, and 3 download-retry tests against a local 503 server). See the checks below. |
| Go suite excluding localcore, `go test -race -count=1 -p 1` against local PostgreSQL | exit 0; **56 PASS, 0 FAIL, 0 SKIP**, same as before the change |
| `make web-test` (vue-tsc, eslint, vitest) | typecheck OK, lint clean, **8 files / 26 tests passed** (2 new for `wsURL`) |
| `make desktop-web && make desktop-linux` | built `droidfleet-desktop`, 23.2 MB |
| `make desktop-windows` (cross-compile) | built `droidfleet-desktop.exe`, 24.2 MB. **Not run here** |
| `./scripts/desktop-selftest.sh apps/desktop/build/droidfleet-desktop` | **ok**: origin `wails://wails`, all 8 in-page steps passed in 1.6 s; core ready 4.6 s after launch on a fresh data dir |
| Core startup, fresh data dir then same dir (4 launches) | 3931 ms cold (PostgreSQL download, initdb, migrations); warm 270, 277, 262 ms |
| `scripts/desktop-idle-mem.sh`, 30 s idle after start, one sample | PSS: app 145 MiB, WebKit 270 MiB, PostgreSQL 48 MiB (13 processes), **total 463 MiB** (RSS total 792 MiB). The app process includes the GTK/WebKit UI process, so the Go core cannot be separated |
| PostgreSQL processes left after the app quits | 0 |

`TestDesktopCoreEndToEnd` checks:
- local mode is advertised, and password login returns 400;
- worker routes and `/metrics` return 404 through the UI handler;
- the SPA fallback works;
- the UI CSP's `connect-src` names exactly the loopback listener;
- the database role is neither superuser nor BYPASSRLS;
- PostgreSQL runs with `listen_addresses=127.0.0.1` and no Unix socket;
- the embedded worker comes online;
- a mock device starts, the synthetic app installs, and the demo workflow succeeds;
- a JPEG live frame arrives over the loopback WebSocket from Origin `wails://wails`;
- a foreign Origin gets 403, a missing Origin gets 403, a rebinding Host gets 403, and other paths on the
  listener get 404;
- `local-secrets.json` has mode 0600;
- after a restart on the same data directory: the same owner, the device persists, the worker credential is
  reused (1 worker), and the run is still recorded.

The self-test steps run inside the webview: `ui_rendered`, with no password field and Workers/Usage hidden;
`local_mode`; `events_websocket`; `worker_online`; `device_running` (engine `mock`); `app_installed`;
`workflow_succeeded`; `live_frame`.

**macOS (Apple Silicon) and Windows x64, on GitHub's runners.** These are CI virtual machines, not the
owner's Mac or PC. One run of the `Desktop` workflow on commit fd16426:
https://github.com/piyasak/androidservice/actions/runs/48487677762

Runners:
- **macOS:** `macos-latest`, Apple M1 (Virtual), 7.0 GiB RAM, macOS 26.7.2, arm64.
- **Windows:** `windows-latest`, Windows Server 2025 Datacenter 10.0.26100, 16.0 GiB RAM, x64.

| Check | macOS Apple Silicon | Windows x64 |
|---|---|---|
| `go test -count=1 -v ./services/control-plane/localcore/` | **5 PASS** (`TestDesktopCoreEndToEnd` 7.3 s) | **5 PASS** (`TestDesktopCoreEndToEnd` 14.6 s) |
| Build | `make desktop-macos`: unsigned `DroidFleet.app`, min macOS 13 | `make desktop-windows`: `droidfleet-desktop.exe`, no cgo |
| `./scripts/desktop-selftest.sh` | **ok**: origin `wails://wails`, 8/8 steps in 3.1 s, core ready 8.7 s after launch | **ok**: origin `http://wails.localhost` (WebView2), 8/8 steps in 1.7 s, core ready 10.4 s after launch |
| Core startup, fresh data dir (PostgreSQL download, initdb, migrations) | 7268 ms | 5108 ms |
| Idle memory after 30 s, one sample | RSS: app 236 MiB, WebKit 106 MiB (2 processes), PostgreSQL 151 MiB (13 processes), **total 493 MiB**. macOS has no PSS, so RSS double-counts shared pages | Working set: app 94 MiB, WebView2 309 MiB (6 processes), PostgreSQL 224 MiB (13 processes), **total 627 MiB**. Private bytes total **273 MiB** |
| PostgreSQL processes left after quitting | 0 | 0 after closing the window. **0 after a forced kill** (14 running before it), from the kill-on-close Job Object |

The same run on the Linux runner: self-test ok (8/8 in 1.3 s), PSS total 495 MiB.

These figures are one sample each on shared CI machines, with the mock engine. They are not a benchmark and
say nothing about the owner's hardware or the Android Emulator. The macOS run reports 13 PostgreSQL processes
because the measuring script was fixed: earlier runs counted only the postmaster.

**Fixed while getting CI green:**
- The macOS link failure: `UTType` was undefined until the build linked the `UniformTypeIdentifiers`
  framework.
- On Windows, PostgreSQL outlived an app that was killed. It is now stopped by a Job Object.
- Maven Central sometimes refuses the PostgreSQL download from CI runners. First launch now retries, and CI
  caches the archive (`DROIDFLEET_PG_CACHE`).
- `npm audit signatures` failed on keyless provenance with npm 10. That step now uses npm 11.21.3.

**Open items before release (G4):**
- secrets into Keychain/DPAPI;
- signing and notarization (needs approval);
- host memory measurement on macOS and Windows (phase 3 admission control);
- bundling PostgreSQL in the installer instead of downloading it on first launch.

## Environment the evidence comes from
- Linux x86-64 container with 4 vCPU and 15.7 GiB RAM, kernel 6.18.44, Go 1.26.0, Node 22, PostgreSQL 16.
- `scripts/host-probe.sh`: `kvm=absent`, `binder=absent`, `bin.adb=missing`, `bin.emulator=missing`,
  `bin.launch_cvd=missing`, `docker_daemon=reachable`. **Real Android cannot run on this host.**

## Test evidence (latest runs, 2026-12-09)

| Command | Result |
|---|---|
| `TEST_DATABASE_URL=postgres://…/droidfleet_test go test -race -count=1 -v ./adapters/... ./packages/... ./services/...` | exit 0; **56 PASS, 0 FAIL, 0 SKIP**; server integration package 53.3 s; no data races |
| `make web-test` (vue-tsc, `eslint src --max-warnings 0`, vitest) | typecheck OK, lint 0 warnings, **8 files / 24 tests passed** |
| `docker compose … build controlplane worker-mock` (includes `vite build`) | both images built |
| `./scripts/smoke.sh` against the rebuilt Compose stack | `{"status":"succeeded","steps":15,"failed":[]}`, screenshot `image/jpeg 200`, viewer denied, **`SMOKE OK`** |
| `npx playwright test --trace off` (tests/e2e) against the Compose stack | **7 passed (12.4 s)** |
| `services/vision/.venv/bin/pytest -q` | **6 passed** |
| `go vet` + `gofmt -l` (Go sources) | clean |
| `openapi-spec-validator packages/contracts/openapi.yaml` | **OK** (OpenAPI 3.1) |
| `TestOpenAPICoversRoutes` | 97 operations documented and routed, no drift |
| `promtool check rules/config` (earlier run) | SUCCESS |
| Prometheus (`--profile monitoring`) | target `droidfleet-controlplane` **up**; all 6 alert rules `health=ok`; `df_devices{engine="mock",state="running"}=1` after creating a device |
| Grafana 12.1.0 | health OK; datasource `Prometheus` "Successfully queried"; dashboard "DroidFleet overview" provisioned; 9 of 12 panels return series, the other 3 are empty because there were no devices, 5xx responses or lease expiries at the time |
| Backup/restore drill (docs/runbooks/backup-restore.md) | `pg_dump -Fc` plus artifact tar, then `pg_restore` into a scratch DB: 1.53 s; row counts identical; FORCE RLS preserved |

The smoke run above shows 15 steps because the Compose database still holds the seed from before the
`stop_app` step was added. A fresh database seeds 16 steps.

## Requirements (PRD §5): acceptance evidence

| ID | Status | Evidence (tests are in `services/control-plane/internal/server` unless noted) |
|---|---|---|
| F01 Worker enrollment/heartbeat/drain | Done | `TestEnrollmentTokenRules` (reused, unknown or expired token → 401; revoked → 401; viewer → 403), `TestHeartbeatLossMarksUnknownAndStopsScheduling`, `TestSnapshotCloneCleanTemplateAndDrain` (drained worker gets no placement) |
| F02 Device lifecycle | Done (mock) | `TestDeviceLifecycle`, `TestIdempotencyKey`; delete requires `?confirm=<name>` (E2E typed confirmation) |
| F03 Hardware profiles | Done | `adapters/mock` `TestRejectsUnsupportedSpecAndBadInput`; placement errors list every worker and its reasons; the UI shows requested vs actual |
| F04 Grid + remote control | Done (mock) | `TestStreamingViewAndControl` (single-use tickets, view-only input refused, invalid keys rejected, rate limit), Playwright "live view streams frames and control taps the device" |
| F05 App install/launch/stop | Done (mock) | `executor` `TestUnapprovedAppBlocked`; APK hash approval; `TestAIProposalsArePolicedAndNeedApproval` launches through operations |
| F06 Record and playback | Done (mock) | web `recorder.spec.ts` (secret redaction), `/workflows/from-recording` covered in flows tests, studio replay in Playwright |
| F07 Workflow graph | Done | `packages/contracts/workflow` `TestValidatorRejections`, `TestInputsAndRender`, `TestNodeSpecsCoverCatalogue` |
| F08 Batch, scheduler, cancel | Done | `TestRunCancel`, `TestSchedulerFiresOnceAndRejectsDuplicates`, `TestStaleFencingAndLeaseExpiry`, `TestRunFinalisesUnderConcurrentCompletionAndSelfHeals`, `executor` `TestAssertionFailureAndNoUnsafeRetry`; plan concurrency limits in `TestEntitlementQuota` |
| F09 Logs and metrics | Done | correlation ids on runs and operations; live Prometheus/Grafana check above; `TestReadEndpointsSweep` (metrics summary for all roles) |
| F10 Tenant isolation/RBAC | Done | `TestRBACAndTenantIsolation` (API plus direct RLS checks), `TestCrossTenantWorkerCannotTouchOtherTenantOps`, cross-tenant artifact and stream session → 404, cross-tenant clone → 404 |
| F11 Snapshot/clone | Done (mock) | `TestSnapshotCloneCleanTemplateAndDrain` (a device that used secrets → `not_clean_template`; must be stopped; clone restores, then starts), `adapters/mock` `TestSnapshotRestoreDropsSessionsAndPersistence` |
| F12 Recovery | Done (mock) | `TestRecoveryQuarantine`, lease-expiry requeue versus `needs_reconciliation` in `TestStaleFencingAndLeaseExpiry` |
| F13 AI interpretation | Done | `TestAIProposalsArePolicedAndNeedApproval` (feature flag; schema and policy rejection; approval required; double-approve → 409; audited), vision pytest |
| F14 License/quota | Done (no payments) | `TestEntitlementQuota` (Community 10-device cap → 403 `quota_exceeded`; foreign-tenant or tampered entitlement → 422; admin lacks billing → 403) |
| F15 Multi-node placement | Partial | capacity-aware placement, leases and drain are tested with several in-process workers on one host; no test across physical machines |

## Benchmark (PRD §3, §10)
`make load` (tests/load) runs on a dedicated database, entitlement key, control plane and mock
worker, with `MOCK_BOOT_MS=300`. Result file: `tests/load/results/20261209T184715Z.json`.

| devices | create→running p50/p95 | run wall | per-device run p50/p95 | ok/fail |
|---|---|---|---|---|
| 1 | 531/531 ms | 0.83 s | 54/54 ms | 1/0 |
| 10 | 382/589 ms | 0.84 s | 236/243 ms | 10/0 |
| 50 | 613/696 ms | 1.24 s | 825/873 ms | 50/0 |
| 100 | 649/761 ms | 2.34 s | 998/1221 ms | 100/0 |

**Mock devices only: these numbers measure control-plane overhead.** The PRD targets (100
concurrent devices for 72 h, p95 startup ≤ 60 s, ≥ 98 % success, LAN latency ≤ 200 ms, wall power)
are **unmeasured**. The first sweep found a real bug: a run stuck in `running` after concurrent
completions. It is fixed in 527ee12, with a regression test that fails 3/3 without the fix.

## Defects found and fixed this session (with the test that guards each)
- Run finalisation race under concurrent device completions → `TestRunFinalisesUnderConcurrentCompletionAndSelfHeals`.
- The demo workflow could not be re-run on the same device (app resumed at its home screen) → `stop_app` added first; covered by the same test (5 consecutive runs).
- Metrics summary SQL had an ambiguous column (500 on the overview page) → `TestReadEndpointsSweep`.
- Workflow detail lacked `published_version` (the UI Run button was disabled) → sweep plus Playwright.
- Long-poll claim ignored client disconnect → body drained, so cancellation works.
- README claimed login and stream-input rate limits that did not exist → implemented (`TestLoginIsRateLimited`, `TestKeyedLimiter`, stream burst check).
- The backup runbook used the wrong superuser → found by the drill and fixed.

## Blockers and risks (tracked)

| # | Item | Type | Next step |
|---|---|---|---|
| B1 | No KVM/binder on the build host, so no real Android has run | Hardware | Provision a Linux host with binder (Redroid) or KVM; follow `docs/runbooks/worker-host-setup.md` §7 |
| B2 | AVD and Cuttlefish adapters are probe-only | Scope | Implement once B1 is resolved |
| B3 | Real capacity, 72 h soak and latency targets unmeasured | Hardware | `make load` with a real engine on B1 hosts |
| R1 | Redroid shares the host kernel (`--privileged`) | Security | Dedicate hosts per tenant; documented in README and runbook |
| R2 | No SBOM or external pen test (dependency scanning now in CI) | Security | Add an SBOM step; schedule a pen test before a paid pilot |
| R3 | Single control-plane instance, single-node NATS, no HA | Availability | No HA claims; documented |
| R4 | Local auth has no MFA; rate limits are per instance. Supabase mode ran once against the live project (owner sign-in by emailed link, 2026-12-11) | Security | Use `AUTH_MODE=supabase` (MFA can be enabled in Supabase) or an IdP for production |
| R5 | TLS is not built in | Deployment | Reverse proxy (install runbook) |
| R6 | ~~No first-owner bootstrap without demo seeding~~ | Usability | Resolved on branch: `controlplane -bootstrap-owner` (`169d243`) |
| R7 | Restore drill did not boot a control plane on the restored DB | Ops | Full drill on staging |
| R8 | Image and app licensing: no GMS assumed; approval gate exists | Legal | Review each image before approval |
| R9 | No payment provider; no billing claims | Business | Only with explicit approval |
| D1 | ADR 0006 not yet accepted. Decided 2026-12-10: Apple Silicon only, 16 GB minimum, no team mode in v1. Phase 1 was built on the owner's instruction | Decision | Owner answers §7 questions 3 (Linux desktop) and 4 (distribution channel), sets the §9 gate conditions and reviews phase 1 against G1. Phase 2 needs the owner's Mac and Windows PC. A desktop host with HVF/WHPX would also give the first real-Android evidence (see B1) |

## How to reproduce
```bash
make build && make test-race TEST_DATABASE_URL=postgres://droidfleet:…@127.0.0.1:5432/droidfleet_test?sslmode=disable
make web-test
make env && make compose-up && ./scripts/smoke.sh && make e2e
make load
```
