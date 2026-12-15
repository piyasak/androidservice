# ADR 0006: DroidFleet Desktop, a local VM-style application for macOS and Windows

Status: **Proposed. Awaiting review; gate conditions to be set by the reviewer (see §9).** Date: 2026-12-10.
Owner decisions recorded 2026-12-10: Apple Silicon only on macOS, 16 GB RAM minimum, no team mode in v1 (§7).
Phase 1 implemented on the owner's instruction (2026-12-10). It is not yet signed off: see §10. The gates in §9 are still to be set.
Supersedes: none. Amends: PRD §2–§3 (deployment model) once accepted. Relates to: ADR 0001 (adapters),
ADR 0003 (queue), ADR 0004 (streaming).

## 1. Context
DroidFleet was built as a self-hosted server: a control plane, PostgreSQL, NATS and remote worker hosts.
Everything except real Android has been verified, because real Android needs hardware virtualization
(KVM, binder or a hypervisor), and neither the development host nor the free cloud tiers provide it
(see PROGRESS.md, blocker B1).

Most target users already own a machine that can run Android at near-native speed: an Apple Silicon Mac
or a Windows PC with virtualization enabled. The product owner's requirements for this direction are:

- **Platforms:** macOS and Windows.
- **Performance:** fast, meaning quick instance start, a smooth screen, and low idle overhead.
- **Cost:** low, meaning no servers to rent and few or no paid tools.

## 2. Decision (summary)
Build **DroidFleet Desktop**: a single installable application that manages Android instances on the
local machine, the way a VM manager manages virtual machines. You can create, start, stop, snapshot and
clone instances, view and control them in windows or a grid, and record and run workflows across them.
The existing server product stays. Joining a team server as a worker is **not in v1** (owner decision,
2026-12-10); it remains a possible later phase (phase 5), so the server investment is not abandoned.

## 3. Decision details

### 3.1 Supported platforms (v1)
| Platform | Status | Notes |
|---|---|---|
| macOS 13+ on Apple Silicon (M1 or newer) | **Supported** | Primary performance target |
| Windows 10/11 x64, virtualization enabled in firmware | **Supported** | |
| macOS on Intel | **Not supported** | Owner decision 2026-12-10: Apple Silicon only. Installer and host check refuse Intel Macs |
| Windows on ARM | Not in v1 | Emulator support is limited |
| Linux | Not in v1 | Already served by the server product with Redroid |

**Minimum RAM: 16 GB** on both platforms (owner decision 2026-12-10). The host check refuses machines with
less, and default profiles and capacity targets are set for 16 GB.

### 3.2 Android engine
- **The official Android Emulator** is the primary engine. The `avd` adapter (probe-only today) becomes
  fully functional.
  - **macOS:** ARM64 system images on Hypervisor.framework, so no instruction translation.
  - **Windows:** x86_64 images on **Windows Hypervisor Platform (WHPX)**. On hosts without Hyper-V, use the
    **Android Emulator Hypervisor Driver (AEHD)**. The app detects which applies and guides the user.
    Intel HAXM is discontinued and is not used. Windows Subsystem for Android is discontinued and is not used.
- **Host GPU rendering** is on by default (Metal on macOS, DirectX/ANGLE on Windows). Software rendering
  is only a fallback.
- **Physical phones over USB** use the existing `adb` adapter, limited to an explicit allowlist of serials.
- The `mock` engine stays for tests, demos and CI. Mock instances remain labelled MOCK.

### 3.3 Performance design
1. **Golden snapshots plus Quick Boot.** Build one clean "golden" instance per profile. New instances clone
   from it and start from the emulator snapshot instead of a cold boot. The 2–5 s start target is an
   estimate to be measured, compared with 30–60 s for a cold boot.
2. **Headless by default.** Instances run without an emulator window. Only the focused instance streams at
   full frame rate; thumbnails stream at 1–2 fps; hidden instances stream nothing.
3. **Zero-copy local screen.** Frames come from the emulator's gRPC control API, using the shared-memory
   transport where available. The JPEG-over-WebSocket path (ADR 0004) is kept only for team mode.
   Shared-memory availability must be confirmed in the phase-2 spike.
4. **Lite profile.** 720×1280, 2 vCPU, 2 GB RAM, no audio and no camera, with optional ATD
   ("Automated Test Device") images that run fewer background services. Use this profile for automation;
   use full profiles for manual use.
5. **One-process core.** The control plane and worker are linked into one Go process with the existing
   in-memory bus (`NATS_URL=memory`). No NATS server, no network hop to the worker.
6. **Admission control.** Before starting an instance, the app checks free RAM and disk against measured
   per-instance usage, keeping a reserve. It refuses with a reason rather than letting the host thrash.

Capacity hypotheses, **not measured**: Apple Silicon with 16 GB runs about 4 lite instances, with 32 GB
about 8; a Windows PC with 16 GB runs about 3–4. These are verified in phase 2 and must not be published
before then.

### 3.4 Application architecture
```
┌──────────── DroidFleet Desktop (single app, single process) ───────────┐
│ Wails shell: native window + existing Vue 3 UI (system WebView)        │
│   UI ⇄ Go via Wails bindings (in-process IPC, no TCP port for the UI)   │
│ Go core: scheduler · workflow executor · recorder · reconciler          │
│   storage: embedded PostgreSQL (v1), local data dir                     │
│   bus: in-memory                                                        │
│   engines: avd (new) · adb · mock                                       │
└────────────────────────────────────────────────────────────────────────┘
          post-v1 only (phase 5): enroll as a worker of a team server (ADR 0003 protocol)
```
- **Shell: Wails** (Go and the system WebView: WebKit on macOS, WebView2 on Windows). It reuses the Go
  backend and the Vue UI unchanged, with a small footprint.
- **Storage: embedded PostgreSQL for v1.** The code relies on PostgreSQL-specific features (row-level
  security, `SKIP LOCKED`, `jsonb`, advisory locks), so embedding PostgreSQL keeps it unchanged. SQLite is
  revisited only if the idle footprint or installer size is unacceptable in phase 1.
- **Local mode** is a configuration of the same code, not a fork:
  - one implicit owner;
  - no login screen;
  - tenancy, worker-enrollment and billing screens are hidden;
  - tenant isolation still runs, with a single tenant.
- **Licensing** keeps the existing offline Ed25519-signed entitlements. A free or Pro split by instance
  count needs no server.

### 3.5 Security (local mode)
- **No listening port for the UI.** The UI talks to Go through Wails in-process bindings.
- If a local listener is needed (for example, for streaming), it:
  - binds to `127.0.0.1` only;
  - requires a random token generated at each launch;
  - checks the `Host` and `Origin` headers, to block browser CSRF and DNS rebinding against localhost.
- **ADB, gRPC and emulator console** stay on loopback. The emulator's gRPC uses its token authentication.
- **Running programs:** external processes (emulator, adb) run only through `adapters/execx`, with an
  allowlist and validated arguments. sdkmanager and avdmanager are not used (they need Java): the app writes
  AVD files itself and installs SDK packages with `adapters/avd/sdksetup`.
- **Data:** secrets are encrypted at rest, with the key in the macOS Keychain or the Windows Credential
  Manager (DPAPI). Screen content is not logged.
- The ground rules in `CLAUDE.md` are unchanged:
  - authorized test automation only;
  - no identity or device spoofing, no attestation bypass, no bulk account creation, no fake engagement.

### 3.6 Licensing and distribution
- **The Android SDK, emulator and system images are not bundled.** The app downloads them from Google's
  official repository only after the user accepts the Android SDK licence in the app, and records that
  acceptance.
- **Default images:** AOSP or Google APIs only. Google Play images only if their licence terms permit the
  intended use.
- **Distribution:**
  - **Early:** unsigned builds for internal testers (cost USD 0).
    - macOS: the user has to choose right-click → Open.
    - Windows: SmartScreen shows a warning.
  - **Later:** signed and notarized builds.
    - macOS: Apple Developer Program, USD 99/year.
    - Windows: Microsoft Trusted Signing, about USD 10/month if eligible, or an OV certificate.
    - Paid signing needs owner approval (`CLAUDE.md`: no paid services without approval).

### 3.7 Phases
| Phase | Deliverable | Where it's built and verified |
|---|---|---|
| 1 | Wails shell, one-process core, embedded PostgreSQL, in-memory bus, local mode, mock engine | Cloud dev environment; Windows cross-compile to be confirmed |
| 2 | `avd` engine: SDK download with licence acceptance, host checks (Hypervisor.framework / WHPX / AEHD), create/start/stop, golden snapshot and clone, app install, gRPC frames and input. **Measure capacity and start time.** | Owner's Mac and Windows PC |
| 3 | Instance windows, grid view, multi-instance workflow runs, admission control, recorder in local mode | Owner's machines |
| 4 | Installers (`.dmg` / `.msi`), auto-update, optional signing | Owner's machines |
| 5 | **Not in v1.** Team mode: desktop enrolls as a worker of a team server | Both; only if approved after v1 |

## 4. Alternatives considered
| Option | Why not chosen |
|---|---|
| Keep server-only; host workers on free cloud | Free tiers lack KVM or binder, sleep when idle (Render) or have small, unreliable capacity (Oracle ARM) |
| Electron shell | About 300 MB+ RAM and installer per app; would add a Node backend layer |
| Tauri shell | Light, but a Rust shell plus a Go sidecar means two runtimes; Wails keeps one |
| Native UIs (SwiftUI + WinUI) | Two UIs to build; throws away the working Vue UI |
| Bundle the emulator and images in the installer | Licence terms; installer size of several GB |
| Port to SQLite now | Large rewrite of data-access code (RLS, `SKIP LOCKED`, `jsonb`) before any user value |
| Windows Subsystem for Android | Discontinued |
| Intel HAXM | Discontinued |

## 5. Consequences
**Positive**
- Real Android on hardware users already own; no hosting cost.
- Reuses most of the codebase: workflow model, executor, recorder, studio UI, adapters, licensing, tests.

**Negative or costs**
- Two desktop platforms to test, each with its own virtualization stack.
- Platform-specific installer and signing work.
- An embedded database to manage (start/stop, upgrades, backups of the local data directory).

**Constraint:** phases 2–4 cannot be verified in the cloud development environment. They need the owner's
Mac and Windows machines, either connected to the session or used to run the test steps.

## 6. Risks
| # | Risk | Mitigation |
|---|---|---|
| D1 | Capacity and boot-time targets miss on 16 GB machines | Lite profile, headless default, admission control; publish only measured numbers |
| D2 | WHPX/AEHD setup friction on Windows (Hyper-V and BIOS settings) | Host-check wizard with exact steps; document admin-only steps, never change them silently |
| D3 | Emulator gRPC shared-memory transport unavailable or unstable on a platform | Fall back to gRPC frames with encoding; decide in the phase-2 spike |
| D4 | Embedded PostgreSQL footprint or installer size too large | Measure in phase 1; SQLite migration path |
| D5 | Unsigned builds blocked by OS policy for some users | Signing in phase 4, after approval |
| D6 | Misuse risk typical of multi-instance Android tools | Ground rules in §3.5; no spoofing or fingerprint features; audit log stays on |
| D7 | Wails cross-compile from Linux for Windows does not work as expected | Build on the Windows machine or a CI Windows runner |

## 7. Open questions for the reviewer
1. ~~Do v1 testers include Intel Macs?~~ **Answered 2026-12-10: no. Apple Silicon only.**
2. ~~Is the minimum RAM to support 8 GB or 16 GB?~~ **Answered 2026-12-10: 16 GB minimum.**
3. Should Linux desktop be in scope later, or stay server-only?
4. What is the distribution channel (direct download, internal only, app stores)? It drives the signing timeline.
5. ~~Is team mode (phase 5) required for v1?~~ **Answered 2026-12-10: no team mode in v1.**

## 8. Verification
Each phase's results are recorded in PROGRESS.md the same way as now: exact command, real output summary,
machine model and RAM. Numbers from mock instances are never presented as emulator performance.

## 9. Gate conditions (to be defined by the reviewer)
> The reviewer sets the conditions that must hold before each phase may start or be called done. The
> candidates below are **suggestions only** and are not binding until the reviewer edits this section and
> changes the status to Accepted.

| Gate | Condition (reviewer to fill) | Suggested candidates |
|---|---|---|
| G0: ADR accepted | | Remaining open questions in §7 (3 and 4) answered; PRD amendment agreed |
| G1: Phase 1 done | | Desktop app launches on macOS and Windows; mock instance create/run workflow works; existing CI green; idle RAM of the app measured and recorded |
| G2: Phase 2 done | | Real instance created, started and controlled on both platforms; cold-boot and snapshot-start times measured (p50/p95, n ≥ 20); max stable lite instances measured on the owner's machines |
| G3: Phase 3 done | | Workflow runs on N real instances with recorded success rate; screen latency measured; admission control refuses when over capacity |
| G4: Release | | Installers built; licence-acceptance flow verified; security review of local mode (no open UI port, loopback-only listeners, token checks) done |

## 10. Implementation status

### Phase 1 (mock engine): implemented 2026-12-10, awaiting owner review against G1

| Part | Where |
|---|---|
| One-process core: embedded PostgreSQL, control plane in local mode, in-memory bus, in-process worker | `services/control-plane/localcore` |
| Local-mode hooks: owner bootstrap, `local_mode` and `ws_base` in `/auth/config`, password login refused | `services/control-plane/internal/server/local.go`, `h_auth.go` |
| UI local mode: no login; tenancy, worker enrollment, billing and members hidden | `apps/web` |
| Wails shell: startup splash, single-instance lock, `--selftest` | `apps/desktop` (separate Go module) |
| Builds and self-test on macOS, Windows and Linux runners | `.github/workflows/desktop.yml`, `make desktop-*` |

**Decisions taken while building, and deviations from this ADR:**
- **Wails v2 (v2.17.2), not v3.** v2 is the mature line.
- **WebSockets go through the loopback listener allowed by §3.5.** The Wails v2 asset server does not
  support WebSockets, so live streams and tenant events use a loopback listener.
  - It binds `127.0.0.1` on a random port.
  - It serves only `/api/v1/stream` and `/api/v1/events`.
  - It requires `Host` to equal the listener address and `Origin` to be the webview (`wails`,
    `wails.localhost`).
  - Both endpoints still need their existing single-use tickets.
  - The UI CSP allows `connect-src` to exactly that address.
  - All other API traffic stays in-process.
- **Embedded PostgreSQL** comes from `fergusstrange/embedded-postgres`. Binaries are the zonky builds,
  downloaded from Maven Central on first launch and cached in the data directory; they are not bundled.
  - The PostgreSQL License permits this.
  - The download is checked against the published SHA-256 when available.
  - The control plane connects as a `NOSUPERUSER NOBYPASSRLS` role, so row-level security still applies.
  - Only the core knows the superuser password.
  - The library runs `initdb` and `pg_ctl` itself, with argv arrays and no shell. This is a third-party
    exception to the `execx` rule. Our own call (stopping a stale server) goes through `execx`.
- **Secrets are in `local-secrets.json`, mode 0600.** These are the JWT key, the AES key for workflow
  secrets and the database passwords. **Moving them into Keychain/DPAPI is still open and required for G4.**
- The core refuses to run as root, because PostgreSQL will not initialise as root.
- The worker now measures free disk on Windows. Host memory on macOS and Windows is **not yet measured**.
  Admission control (phase 3) needs it.
- **On Windows the core joins a kill-on-close Job Object** before starting PostgreSQL. Ending the app
  without its shutdown (End task, a crash) therefore also ends PostgreSQL. On macOS and Linux, a server left
  running is stopped at the next launch.
- **First launch retries the PostgreSQL download**, and `DROIDFLEET_PG_CACHE` can point at a shared archive
  cache, which CI uses. Downloading on first launch is a phase 1 shortcut: G4 should require PostgreSQL to be
  bundled in the signed installer.

**Evidence:** recorded in PROGRESS.md with the exact commands and outputs. On the GitHub runners (CI VMs,
not the owner's hardware, one sample each, mock engine):

| Runner | Self-test | Core start, fresh data dir | Idle memory after 30 s |
|---|---|---|---|
| macOS, Apple M1 (Virtual) | ok, 8/8 steps | 7.3 s | 493 MiB RSS |
| Windows Server 2025 x64 | ok, 8/8 steps | 5.1 s | 627 MiB working set, 273 MiB private |
| Linux x64 | ok, 8/8 steps | 2.3 s | 495 MiB PSS |

### Phase 2a (Mac): `avd` engine started 2026-12-11
Owner's Mac: Apple M3 Max, 36 GB RAM, 14 cores, macOS 26.5.1. SDK under `~/Library/Android/sdk` (licences
accepted by the owner): emulator 37.3.10, platform-tools 37.0.3, `system-images;android-35;google_apis_playstore;arm64-v8a`.
- **Adapter** (`adapters/avd`): create (writes the AVD files itself, so no avdmanager or Java at run time),
  headless start on a loopback console/ADB port pair, stop through the console (saves the quick-boot
  snapshot), delete, install/launch/stop app, input, screenshot, UI tree, named snapshots. Contract tests
  use fake binaries.
- **Real emulator** (`AVD_INTEGRATION=1 AVD_BOOT_RUNS=20 go test -run Integration ./adapters/avd`), Pixel-size
  1080×2400, 4 vCPU, 4 GB: cold boot 16.5 s; screenshot 1080×2400; UI tree 34 nodes; snapshot start
  n=20 min 3.1 s, p50 3.1 s, p95 3.2 s, max 4.1 s. Within the 2–5 s estimate in §3.3.
- **Spike script** (avdmanager-created AVD, same image): cold boot 21 s, Play Store package present, every
  listening socket on 127.0.0.1 or ::1.
- **Desktop wiring:** the embedded worker registers `avd` next to mock and stops emulators on quit. Every
  tenant gets a `phone-arm64` profile and an `android-15-google-play-arm64` image record (approved only in
  local mode). `AVD_INTEGRATION=1 go test -run TestDesktopCoreRealAndroid ./services/control-plane/localcore`:
  create + cold boot through the desktop API 17.6 s, live frames over the loopback WebSocket (a real
  1080×2400 lock screen), stop, snapshot start 3.3 s, delete. Desktop self-test (mock) 8/8 with the new build.
- **Found and fixed on the way:** worker memory was 0 MB on macOS/Windows (only `/proc/meminfo` was read),
  so a real engine could schedule nothing; rebuilt bundles were killed at launch (in-place binary copy,
  no bundle signature); the self-test handed over to an open copy of the app.
- **Templates, clones and reset (2026-12-12):** a stopped device becomes a template ("Take snapshot"). The
  template is an APFS copy-on-write copy of the AVD, so it takes no extra disk until files change. A clone is
  copied the same way. The quick-boot snapshot files are rewritten to name the clone (the names have equal
  length, so byte offsets do not move), which lets the clone load the snapshot and skip a cold boot.
  "Reset to template" (device.manage) puts a clone back to its template. F11: a device signed into any
  account (`dumpsys account`, read at stop) cannot become a template. A device not yet checked must be
  started and stopped once first. Each clone and reset clears data of every user-installed app (`pm clear`).
  Real emulator, adapter (`AVD_INTEGRATION=1 go test -run TestAVDIntegrationTemplate ./adapters/avd`):
  template 0 s and about 0 extra disk; clone 4.7 s and 18 MB (it loaded `default_boot` in 906 ms, no cold
  boot); clone start 3.1 s; reset 8.7 s. Through the desktop API
  (`AVD_INTEGRATION=1 go test -run TestDesktopCoreRealTemplate ./services/control-plane/localcore`): golden
  cold boot 16.6 s, stop 3.4 s, template ready 0.2 s, clone ready 3.9 s, clone running 3.3 s, reset 5.3 s.
  Without the snapshot rewrite a clone took 13.9 s, cold-booted and used 2.5 GB. Copy-on-write is macOS
  only; other hosts get an error for now.
- **First-launch Android setup (2026-12-14):** on first launch, while real Android is missing, the app opens
  *Set up real Android*: the packages and their sizes, each Google licence in full with its own checkbox,
  then one button. `adapters/avd/sdksetup` downloads platform-tools, the emulator and the Android 15 Google
  Play image from `dl.google.com` (stable channel only), checks size and the repository's SHA-1, unpacks
  with real-path checks (no zip slip, no escaping symlinks) and moves each package into place only when
  complete. Install refuses to start until every licence the packages need has an acceptance with the
  SHA-256 of the exact text shown; acceptances are kept in the app's data folder
  (`android-sdk-licences.json`). It also writes each package's `package.xml` as sdkmanager does.
  *Correction (2026-12-15):* this entry first said the emulator needs the system image's `package.xml` for
  the guest's UI tree dump. That was wrong: the dump also failed on the owner's own sdkmanager SDK (2 of 6
  boots). The real cause is that `uiautomator dump` sometimes answers with an error right after boot; the
  adapter now retries it (6 of 6 boots passed). The `package.xml` files stay, so the SDK matches one that
  sdkmanager installed.
  When the install ends, the engine re-reads the SDK and the worker reports it at once, with no restart.
  The routes are `/desktop/android-sdk` (status), `/install` and `/cancel`, reached only through the
  webview. Real run on the owner's Mac into an empty folder: 2.12 GB downloaded and installed in 1 min 41 s
  (3.5 GB on disk); an emulator from that SDK cold-booted in 16.4–17.5 s with a 34-node UI tree. Desktop
  self-test 9/9 with the owner's SDK (state `installed`) and with an empty SDK folder (`needs_setup`, 3
  packages, 2 licences). Not yet: resuming a broken download (it starts again), a free-disk check before
  starting.
- **Not yet:** gRPC frames (frames are adb screenshots sent as PNG, about 0.7 MB each), capacity (max stable instances),
  Windows on a real PC (2b, below).

### Phase 2b (Windows): real Android runs on a hosted Windows runner (2026-12-15); owner's PC not yet
The hosted `windows-latest` runner reports `WHPX(10.0.26100) is installed and usable`, so the manual CI job
*Real Android (Windows x64, manual)* in `.github/workflows/desktop.yml` runs the real path end to end. Run
49452611620 (Windows Server 2025 VM, no GPU, so `-gpu swiftshader_indirect`):
- DroidFleet's installer into an empty folder: platform-tools 37.0.3, emulator 37.3.10 and
  `system-images;android-35;google_apis_playstore;x86_64` r9, 2.12 GB in 32 s (42–44 s in two earlier runs).
  The runner image's SDK has Google's licences accepted by the image; the test proceeds only for those.
- Probe: supported, Android 15, x86_64, WHPX usable.
- Cold boot 1 min 49 s (2 min 18 s and 2 min 56 s in earlier runs); screenshot 1080×2400; UI tree 33 nodes;
  snapshot start n=3: 2.5 / 2.6 / 3.8 s.
- Template, clone and reset (plain copy, no copy-on-write on Windows yet): gold cold boot 1 min 45 s, stop
  3.6 s, template 57.8 s, clone 42.3 s (it loaded `default_boot` in 271 ms, no cold boot), clone start 2.5 s,
  reset 44.4 s, start after reset 2.4 s. Disk use is not measured on Windows yet (the test reads 0 there).
- These are a CI VM's numbers with software rendering; a PC with a GPU should boot faster. They are not
  the owner's PC's numbers.

Found on Windows and fixed (each with a test that fails on the old code):
- **Stop:** `emulator.exe` is a launcher that returns as soon as it is told to quit while the VM is still
  saving its snapshot, so Stop reported "running". Stop and Start now wait until adb no longer lists the
  device and its console port is closed.
- **Delete:** the emulator's helpers kept `emulator.log` open for a moment after stop and Windows refuses to
  delete an open file. Removal retries for up to 30 s, and a delete or reset that still cannot remove the
  files reports it. After the run only the shared `adb` server was left running (normal).
- **UI tree:** `uiautomator dump` sometimes answers with an error right after boot (also on the Mac, 2 of 6
  boots). It is retried up to three times; 6 of 6 Mac boots passed after the change.

Other Windows work: the engine runs the emulator's own `-accel-check` and, if acceleration is missing,
explains the admin steps (turn on *Windows Hypervisor Platform*, or install AEHD; enable virtualization in
firmware), which the setup screen shows instead of "ready"; the app never changes them itself. The default
SDK folder is `%LOCALAPPDATA%\Android\Sdk` (Android Studio's). The desktop catalog offers its own CPU's
entry (`phone-x86_64` / `android-15-google-play-x86_64` on a PC); a server tenant gets both, unapproved.
Each desktop CI runner reports the acceleration check in its job summary.

Not yet: a run on the owner's Windows PC (setup screen, live frames, per-device resources, capacity),
copy-on-write clones on Windows (ReFS/Dev Drive block cloning), Windows disk measurement.

### Storage: "fresh on every start" clones (2026-12-15)
Each real device costs about 4–7 GB, mostly its quick-boot memory snapshot (about the size of its RAM) and its
data disk. A clone made with `fresh_start` runs with `-no-snapshot-save`: it always starts from the state it
was cloned (or reset) to, never rewrites its snapshot, and its data disk stops growing after the first session.
The memory snapshot is only shared with the template where the file system copies on write (APFS today).
Measured on the owner's Mac: changes are discarded, starts 3.1–5.2 s, stops 1.7–2.5 s, about 0.35 GB of free
disk used over three sessions. The flag is stored in the device's `requested_spec` and applied by the worker
after the restore (`adapters.FreshStarter`); the mock engine only records it. Stop now saves explicitly through
the console, because the emulator skips its own save on exit after a short run. Not yet: switching an existing
device to or from fresh mode (it is set when cloning), and a smaller system image (ATD, about 0.7–0.8 GB instead
of 1.8 GB) for apps that do not need Google services.

### Phases 3–5
Not started.
