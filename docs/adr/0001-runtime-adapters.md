# ADR 0001 — Runtime adapters and host strategy

Status: Accepted (S0). Date: 2026-12-09.

## Context
DroidFleet must run Android devices on heterogeneous hosts (PRD §3, §6). Cloud containers frequently lack
`/dev/kvm` and the Android binder driver. The development host for this repository (Ubuntu 24.04, x86-64,
4 vCPU, 15 GiB, no `/dev/kvm`, `CONFIG_ANDROID_BINDER_IPC` not set) can run neither Cuttlefish nor Redroid.

## Decision
- A single Go interface `adapters.Runtime` (Probe, Create, Start, Stop, Delete, Inspect, InstallApp, LaunchApp,
  StopApp, Input, Screenshot, UITree, Stream, Snapshot, Restore). Every call takes a `context.Context` with deadline.
- Capabilities are negotiated, not assumed: `Probe` returns `Capabilities` (supported flag + human-readable
  reasons, ABIs, max RAM/CPU, snapshot/stream support). The worker reports probe results in each heartbeat; the
  control plane rejects device/profile requests that no online worker can satisfy, with the reason.
- Unsupported operations return `adapters.ErrUnsupported` (typed `*adapters.Error{Code:"unsupported"}`), surfaced
  to the API as HTTP 422 `unsupported_operation`.
- Adapters: `mock` (fully functional simulator incl. a synthetic test app), `redroid` (Docker CLI + ADB on
  127.0.0.1), `cuttlefish` (`launch_cvd`/`stop_cvd`), `avd` (Android Emulator), `adb` (physical/authorized devices).
  All real adapters share `adapters/adbx` for input/screencap/uiautomator/install.
- External processes only through `adapters/execx`: allowlisted executable names resolved via `PATH` at start,
  argv arrays, validated arguments (regex per argument class), timeouts, output size limits.
- Real adapter choice for S2 on Linux: **Redroid** (lower ceremony than Cuttlefish, ARM64+x86-64). On macOS Apple
  Silicon: AVD. Because this host lacks binder and KVM, real adapters are verified only by contract tests with
  fake executables and by the probe reporting "unsupported: <reason>". This is recorded as a hardware blocker.

## Consequences
- Redroid shares the host kernel and needs `--privileged`; it is not a hostile multi-tenant boundary. Workers are
  tenant-owned (ADR 0002) so a host never mixes tenants.
- No Google Play / GMS images are assumed; image sources are admin-registered with license notes.
