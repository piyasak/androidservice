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
  installs, and `supabase` (verify Supabase Auth HS256 JWTs with the project JWT secret, map `sub` to users).
  Supabase mode is implemented but **not tested against a live Supabase project** (no credentials provided).
- Workers belong to exactly one tenant. Enrollment uses a one-time, expiring enrollment token created by an admin;
  enrollment returns a worker credential (random 256-bit secret, stored as SHA-256, expiring, revocable).
- Live-control and event websockets use short-lived, single-purpose tickets (HMAC-signed, scoped to tenant, user,
  device, permission, ≤5 min).
- Artifacts are fetched through HMAC-signed, short-lived URLs bound to tenant and artifact id.
