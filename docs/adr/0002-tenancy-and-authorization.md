# ADR 0002 — Tenancy, authentication and authorization

Status: Accepted (S0).

## Decision
- Shared database, `tenant_id` on every tenant-owned row, scoped unique constraints.
- Authorization is mandatory in the backend: every handler resolves the caller's membership for the tenant in
  the URL/JWT and checks a permission from a static role→permission map (owner, admin, operator, viewer, auditor).
  `tenant_id` from the client is never trusted without a membership lookup.
- Defense in depth: tenant-scoped queries run in a transaction that executes `set_config('app.tenant_id', …, true)`;
  PostgreSQL RLS policies (`FORCE ROW LEVEL SECURITY`) restrict rows to that tenant. System tasks (scheduler,
  reconciler, worker protocol) set `app.system = 'on'` explicitly and still filter by tenant in SQL.
- Auth modes: `local` (built-in users table, Argon2id passwords, HS256 access tokens, 15 min) for self-hosted
  installs, and `supabase`. Supabase mode verifies tokens against the project's JWKS (ES256/RS256/EdDSA). The
  legacy HS256 secret is optional. It also checks `iss`, `aud=authenticated`, `role=authenticated` and refuses
  anonymous sign-ins, then maps `sub` to `users.external_id`.
  Linking is invite-only. The first sign-in claims an invited, unlinked account whose address Supabase Auth
  reports as confirmed (`/auth/v1/user`). Nothing creates users or memberships from a Supabase sign-up.
  The first owner comes from `controlplane -bootstrap-owner` (one-time).
  The control plane refuses to start as a superuser or `BYPASSRLS` role, which is what Supabase's
  `postgres` is. Supabase mode is tested with a local stand-in for Supabase Auth. It is **not yet tested
  against a live Supabase project**.
- Workers belong to exactly one tenant. Enrollment uses a one-time, expiring enrollment token created by an admin;
  enrollment returns a worker credential (random 256-bit secret, stored as SHA-256, expiring, revocable).
- Live-control and event websockets use short-lived, single-purpose tickets (HMAC-signed, scoped to tenant, user,
  device, permission, ≤5 min).
- Artifacts are fetched through HMAC-signed, short-lived URLs bound to tenant and artifact id.
