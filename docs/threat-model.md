# DroidFleet AI — Threat model (S0, STRIDE summary)

Assets: tenant devices and app data, workflow secrets, artifacts (screenshots), worker credentials, entitlements,
audit log. Actors: tenant users (owner/admin/operator/viewer/auditor), workers, anonymous internet, malicious tenant,
compromised worker host, untrusted screen content / AI output.

| Threat | Vector | Mitigation (implemented unless noted) |
|---|---|---|
| Spoofing user | stolen/forged JWT | HS256 with server secret, 15 min expiry, membership lookup per request; Supabase mode: JWKS-verified tokens with issuer/audience/role checks, invite-only linking by confirmed email |
| Spoofing worker | stolen credential | hashed credential, expiry, revocation; worker scoped to one tenant; claims limited to own operations |
| Tampering with jobs | replay/duplicate NATS messages | DB claim with SKIP LOCKED + fencing token; NATS is a hint only |
| Cross-tenant access (API) | ID guessing | every query filters tenant_id + RLS; tests in `services/control-plane/internal/api/security_test.go` |
| Cross-tenant access (stream/artifact/queue) | reused ticket/URL, worker claiming other tenant's ops | tickets/URLs bind tenant+resource; claim SQL filters worker_id; tests |
| Command injection | device names, package names into CLI | `execx` allowlist + argv + per-arg validation; no shell |
| Public ADB | adapter misconfiguration | ADB bound to 127.0.0.1; probe warns otherwise |
| Secret leakage | logs, job payloads, recordings | secrets AES-GCM encrypted, resolved JIT, redacted in recordings and audit metadata |
| Prompt/screen injection | malicious on-screen text | screen text treated as data; AI output schema-validated, policy-checked, human approval for sensitive actions |
| SSRF via HTTP node | workflow calling internal hosts | only admin-approved integration base URLs; private/loopback IPs blocked unless explicitly allowed |
| DoS | many devices/runs | server-side quotas from signed entitlements; bounded loops/retries/delays; request size limits |
| Repudiation | disputed actions | append-only audit_events with actor, request id, outcome |
| Hostile tenant on shared kernel | Redroid container escape | workers are tenant-dedicated; documented: Redroid is not a hostile-tenant boundary |
| Entitlement forgery | editing license | Ed25519 signature verification server-side |

Open gaps (tracked in PROGRESS.md): TLS termination is delegated to a reverse proxy (not bundled); no WebRTC;
no external secret store (KMS/Vault) integration; no SBOM signing; Supabase mode not yet tested against a live
project (covered by tests with a local stand-in for Supabase Auth).
