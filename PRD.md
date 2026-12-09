# DroidFleet AI — PRD v1.0
Status: Proposed, not benchmarked. Product owner approval required for commercial release.

## 1. Vision and scope
A self-hosted, private-cloud Android device fleet and authorized mobile workflow automation product. Scale from one worker to 100 concurrent devices, with 1,000 as a future design target. Initial customers: software QA, enterprise mobile RPA, authorized app operators. Support user-owned or explicitly authorized devices and applications. Exclude bulk account creation, fake engagement, CAPTCHA/attestation bypass, identity spoofing, and unauthorized access. Device profiles describe virtual capabilities, not genuine hardware identity.

## 2. Architecture and stack
Vue 3/TypeScript/Vite/Tailwind/shadcn-vue/Vue Flow; Go control plane and worker; PostgreSQL/Supabase Auth; NATS JetStream; S3-compatible artifacts; Python FastAPI/OpenCV optional AI service; Prometheus/Grafana. Docker Compose for local control plane, optional Render deployment after checking service/network limits. Workers run natively on Linux or macOS; do not assume cloud containers expose KVM. Outbound authenticated worker connections, no public ADB ports. Browser streaming via authenticated gateway and WebRTC, with screenshot fallback. Separate control and data planes.

## 3. Hardware and runtime strategy
Linux x86-64: Cuttlefish/KVM and Redroid candidates; Linux ARM64: Redroid or supported Cuttlefish builds; macOS Apple Silicon: native ARM64 Android Emulator; physical devices: authorized ADB. Probe actual support at enrollment. Redroid shares a kernel and is not a strong hostile-tenant boundary; dedicate hosts to tenants or use stronger isolation. No assumption that Google Play/GMS redistribution is permitted. Check all licenses and image sources before shipping.

Budget hypotheses (THB, not quotes): used workstation 15–25k for PoC; used EPYC 256GB node 35–50k; two-node pilot 80–120k. Mac M1 16GB useful for ARM compatibility, not primary high-density host. Benchmark 1/5/10/25/50/100 concurrent devices; record workload, engine, resolution, memory, CPU, GPU, disk, latency, failures and wall power. Capacity admission uses measured resource demand, not advertised vCPU. Reserve 20% RAM initially; tune based on evidence. Do not advertise 100 concurrent until verified. Support thin provisioning with physical disk quotas and free-space checks. No HA claim without spare capacity and tested recovery.

## 4. Roles and screens
Owner: tenant, billing, policy; admin: workers, images, devices; operator: authorized workflows; viewer: read-only; auditor: logs. Screens: overview, fleet grid/list, device factory, device detail/live control, hardware profiles, image/app library, workers, workflow studio, run history, schedules, alerts, audit, users, settings, usage/license. Responsive desktop-first dark/light UI. Clear loading, empty, error, permission and unsupported states. Mock devices explicitly labeled.

## 5. Functional requirements and acceptance
| ID | Requirement | Priority | Acceptance |
|---|---|---|---|
| F01 | Worker enrollment, heartbeat, capabilities, drain | P0 | Expired/revoked credentials rejected; offline workers not scheduled |
| F02 | Device create/start/stop/delete/restart | P0 | Idempotent requests; observed state reconciled; destructive action confirmed |
| F03 | Hardware profiles: CPU RAM disk display DPI Android ABI | P0 | Unsupported settings rejected with reason; actual vs requested displayed |
| F04 | Device grid and remote control | P0 | Authorized session only; input and screen routed to selected device |
| F05 | App install/launch/stop | P0 | Approved APK hash verified; errors reported; no unauthorized app downloads |
| F06 | Record and playback | P0 | Record user actions on owned test app, edit and replay; secrets redacted |
| F07 | Workflow graph | P0 | Versioned graph validates types, edges, bounded loops and required inputs |
| F08 | Batch runs, scheduler, cancellation | P0 | Concurrency limits enforced; duplicate delivery does not duplicate unsafe effects |
| F09 | Logs and metrics | P0 | Correlation IDs, per-step outcomes, resource metrics and alerts |
| F10 | Tenant isolation/RBAC | P0 | Cross-tenant API, queue, artifact and streaming access denied in tests |
| F11 | Snapshot/clone | P1 | Capability gated; only clean templates, no copied credentials; restore tested |
| F12 | Recovery | P1 | Bounded retries, quarantine unhealthy devices, manual intervention |
| F13 | AI screen interpretation | P1 | Structured proposed actions, confidence and policy checks; sensitive actions require approval |
| F14 | Subscription/license/quota | P1 | Server-side quotas; signed entitlements; no payment claims until provider integration |
| F15 | Multi-node placement | P1 | Capacity-aware scheduling, leases, drain and recovery tested |

## 6. Runtime adapter contract
Go interface with Probe, Create, Start, Stop, Delete, Inspect, InstallApp, LaunchApp, Input, Screenshot, Stream, Snapshot, Restore; context deadlines, typed errors, capability flags. Separate adapters mock, AVD, Cuttlefish, Redroid, physical ADB. Implement mock and one real adapter first based on host probe. Unsupported operations return explicit errors. Never build shell commands by concatenating user input; use validated argument arrays and allowlisted executables. Do not expose arbitrary shell to tenants. Track desired and observed state separately. Device states: pending, provisioning, stopped, starting, running, stopping, error, deleting, deleted; heartbeat loss marks unknown rather than falsely stopped.

## 7. Workflow execution
Nodes: manual/scheduled trigger, select device group, start/stop, open approved app, tap selector, swipe, type secret reference, wait for element, screenshot, assertion, condition, bounded loop, delay, approved HTTP integration, human approval, report. Prefer accessibility selectors then image matching; coordinates last. AI proposes structured actions only, never executes arbitrary commands. Treat screen text as untrusted data. Version immutable at execution; each run has device lease, step deadline, cancellation, retry budget, audit trail and artifact retention. Non-idempotent actions require explicit retry policy and reconciliation; no exactly-once claim. Use synthetic test app for end-to-end demos. Do not store OTPs or plaintext passwords.

## 8. Data model
UUID primary keys, UTC timestamps, tenant_id on tenant-owned records, foreign keys and scoped unique constraints. Tables: tenants, memberships, workers, worker_credentials (hashed/revocable), worker_capabilities, device_profiles, android_images, devices, device_leases, apps, device_apps, workflows, workflow_versions (JSON graph), schedules, runs, run_devices, step_runs, artifacts, audit_events, alerts, usage_records, entitlements, secret_refs. PostgreSQL migrations and RLS where applicable; backend authorization mandatory even when using service credentials. Index tenant/status, worker/heartbeat, run/device, schedule/next_run. Encrypt sensitive values via secret store, signed short-lived artifact URLs, configurable retention and deletion. Transactional outbox for job publication; leases with fencing tokens and reconciliation.

## 9. API contract
Versioned /api/v1; OpenAPI spec; cursor pagination, structured errors, request IDs, idempotency keys on mutations. Endpoints: /workers (enroll, heartbeat, drain), /profiles, /images, /devices (CRUD, actions, sessions), /apps, /workflows (versions, validate, publish), /runs (create, cancel, retry), /schedules, /metrics, /alerts, /audit, /usage, /entitlements. Async operations return 202 and operation ID; status endpoint and WebSocket events. Worker protocol uses authenticated TLS and scoped job claims. Never trust tenant_id from client without membership check.

## 10. Nonfunctional requirements
Proposed targets, not measured: 100 concurrent devices for 72h; >=98% successful synthetic workflow runs under defined workload; >=99.5% device availability over agreed observation window; p95 startup <=60s, recovery <=120s, LAN screen latency <=200ms. Measure p50/p95/p99, document sample size and failures. Load tests include offline workers, disk full, process crash, duplicate messages, cancellation, restart and cross-tenant attacks. Backups and restore drill; documented RPO/RTO before paid SLA. TLS, least privilege, dependency scanning, SBOM, license review, secrets rotation, audit and privacy controls. No raw screen content in logs by default.

## 11. Delivery stages
S0: architecture ADRs, threat model, host probe, repo and local Compose. S1: mock fleet end-to-end, auth, DB, worker protocol, UI. S2: real adapter and live control on one supported host. S3: workflow recorder/editor/executor and synthetic app tests. S4: multi-node, monitoring, capacity benchmark, failure recovery. S5: tenant security, licensing, installation docs, paid pilot. S6: optional AI, extra adapters and cloud billing. Each stage requires tests and evidence before claiming completion. Commercial gate: 100-device benchmark, license review, security tests, three paying pilot customers (proposed). Pricing hypotheses: 990 THB/10 devices, 2,990/30, 7,990/100 monthly software-only; validate willingness to pay and support costs.

## 12. Repository layout
apps/web; services/control-plane; services/worker; services/vision; packages/contracts; adapters; db/migrations; infra/compose; infra/monitoring; tests/e2e; tests/load; docs/adr; docs/runbooks; scripts. Root README, Makefile, .env.example, CLAUDE.md, PROGRESS.md. Pin tested dependency versions; no secrets in Git.

## 13. Definition of done
Build/lint/unit/integration/E2E pass for implemented scope; clean install documented; mock vs real clearly distinguished; no fake benchmark or success claim; actual test output recorded; security and licensing gaps tracked; deployment and rollback runbooks; unresolved hardware/provider blockers explicitly documented. User approval required before paid services, external deployment, destructive host operations or production credentials.
