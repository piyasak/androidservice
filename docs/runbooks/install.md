# Runbook: clean install

Scope: a single-node install of the control plane, PostgreSQL and NATS, plus one or more worker
hosts. Two paths are covered: Docker Compose (recommended) and bare binaries.

## 0. Before you start
- Use a Linux x86-64 host for the control plane (2+ vCPU, 4 GB RAM, SSD).
- Decide on TLS. The control plane speaks plain HTTP on 127.0.0.1:8080, so terminate TLS at a reverse proxy
  (Caddy, nginx) on the same host. Do not publish 8080 directly.
- Decide on auth: `AUTH_MODE=local` (argon2id passwords, no MFA) or `AUTH_MODE=supabase` (see
  [Supabase](#supabase-optional-authentication-and-managed-postgresql)).
- Production must set `SEED_DEMO=false`. Demo tenants and passwords are for evaluation only.

## 1. Docker Compose
```bash
git clone <repo> droidfleet && cd droidfleet
make env                                   # random JWT_SECRET, SECRETS_KEY, DB and Grafana passwords
$EDITOR .env                               # set SEED_DEMO=false, PUBLIC_URL=https://fleet.example.com
make compose-up
docker compose -f infra/compose/docker-compose.yml --env-file .env ps   # all services healthy
curl -fsS http://127.0.0.1:8080/readyz     # {"bus":"ok","database":"ok"}
```
With `SEED_DEMO=false` there are no users yet. Create the first tenant and its owner once (see
[First owner](#first-owner)); everyone else is invited from **Settings → Users**.

Optional profiles: `--profile monitoring` (Prometheus + Grafana on 127.0.0.1:9090 and 3000) and
`--profile ai` (vision proposer; also set `VISION_URL=http://vision:8000` and enable AI in
**Settings**).

## 2. Bare binaries
1. PostgreSQL 16:
   ```bash
   sudo -u postgres psql -c "CREATE ROLE droidfleet LOGIN PASSWORD '<strong password>' NOBYPASSRLS NOSUPERUSER"
   sudo -u postgres psql -c "CREATE DATABASE droidfleet OWNER droidfleet"
   ```
   The application role must not be a superuser or BYPASSRLS. Row-level security is the second
   isolation layer.
2. Build with `make build` (Go 1.26, Node 22). This produces `bin/droidfleet-controlplane`, `bin/droidfleet-worker`,
   `bin/licensectl` and `apps/web/dist`.
3. Run `make env`, then edit `DATABASE_URL`, `PUBLIC_URL` and `SEED_DEMO`.
4. Run the control plane under systemd as an unprivileged user, with `EnvironmentFile=/etc/droidfleet/env`,
   `NATS_URL=embedded` (single node) and data directories on persistent disk. Migrations apply
   automatically at start, serialised by an advisory lock.

## First owner
`-bootstrap-owner` applies migrations, creates one non-demo tenant with its owner and the built-in mock
catalog, records `tenant.bootstrap` in the audit log, and exits. It works once: after a non-demo tenant
has an owner it refuses, and it never takes over an existing account.
```bash
# AUTH_MODE=local: the owner password is read from stdin (never a flag, so it stays out of shell history)
read -rs PW && printf '%s\n' "$PW" | ./droidfleet-controlplane -bootstrap-owner lead@example.com \
  -tenant-name "Acme QA" -tenant-slug acme; unset PW
# AUTH_MODE=supabase: no password; the owner signs in through Supabase with this (confirmed) address
./droidfleet-controlplane -bootstrap-owner lead@example.com -tenant-name "Acme QA" -tenant-slug acme
```
With Compose the image's entrypoint is the control plane, so pass the same flags to a one-off container
(`-T` lets the password arrive on stdin):
`docker compose -f infra/compose/docker-compose.yml --env-file .env run --rm -T controlplane -bootstrap-owner lead@example.com -tenant-name "Acme QA" -tenant-slug acme`

## Supabase (optional): authentication and managed PostgreSQL
`AUTH_MODE=supabase` replaces password login with Supabase Auth, and a Supabase project can also host the
database. Supabase is a third-party service: its free plan pauses idle projects and has limits, so check
the plan before relying on it.

**Database.** Never connect as `postgres`: on Supabase it has `BYPASSRLS`, which skips every row-level
security policy, and the control plane refuses to start with it (or with any superuser). Create a dedicated
role and a private schema in the SQL editor. The schema is not exposed through the Data API:
```sql
CREATE ROLE droidfleet LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE SCHEMA droidfleet;
REVOKE ALL ON SCHEMA droidfleet FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA droidfleet TO droidfleet;
ALTER ROLE droidfleet SET search_path = droidfleet;
REVOKE ALL ON SCHEMA public FROM droidfleet;
REVOKE ALL ON SCHEMA droidfleet FROM anon, authenticated, service_role;
ALTER ROLE droidfleet PASSWORD '<strong password>';   -- in the dashboard's SQL editor, not in a file
```
Use the **session pooler** connection string (port 5432, user `droidfleet.<project-ref>`, `sslmode=require`)
as `DATABASE_URL`, or the direct connection if your host has IPv6. Do not use the transaction pooler
(port 6543): the control plane uses prepared statements. Migrations run at start as `droidfleet` and
create every table with forced row-level security.

**Auth settings** (Authentication in the dashboard):
- *URL configuration*: Site URL = `PUBLIC_URL`; add `PUBLIC_URL/login` to the redirect URLs (sign-in links
  return there).
- *Email*: keep **Confirm email** on. Linking needs a confirmed address.
- *JWT signing keys*: asymmetric keys (ES256/RS256) are verified with the project's published JWKS. Leave
  `SUPABASE_JWT_SECRET` empty unless the project still signs with the legacy shared secret.
- *Sign-ups*: an open sign-up grants nothing by itself, because access needs an invitation in DroidFleet.
  To restrict further, disable sign-ups and also invite each user in Supabase.

**Control-plane environment:** `AUTH_MODE=supabase`, `SUPABASE_URL=https://<project-ref>.supabase.co` and
`SUPABASE_PUBLISHABLE_KEY=sb_publishable_...` (or the legacy anon key). Both values are public; never put
a `sb_secret_` / `service_role` key here.

**How users get in.** An owner adds an email address under **Settings → Users**. When that person first
signs in through Supabase, the control plane asks Supabase Auth (`/auth/v1/user`, with the user's own
token) whether the address is confirmed. If it is, the Supabase user id is stored on the invited account
(`users.external_id`) and the link is audited as `auth.supabase_link`. Uninvited accounts get `403
not_invited`, and unconfirmed ones `403 email_unconfirmed`. A linked account is identified by its Supabase
user id from then on.

## 3. Add a worker host
1. In the UI, go to **Workers → Enrollment token** (single use, expires). Copy the token.
2. On the worker host, see [worker-host-setup.md](worker-host-setup.md) and run:
   ```bash
   CONTROL_PLANE_URL=https://fleet.example.com ENROLL_TOKEN=<token> WORKER_NAME=host-01 \
   ENGINES=redroid DATA_DIR=/var/lib/droidfleet ./droidfleet-worker
   ```
   The worker stores its credential in `CREDENTIAL_FILE` (mode 0600). The token cannot be reused.
3. Check **Workers**: the host is online, with capabilities and reasons for any unsupported engines.

## 4. Verify
- `./scripts/smoke.sh` against a stack with demo data (or the equivalent manual flow) prints `SMOKE OK`.
- `make e2e BASE_URL=...` for the UI flow (demo data required).
- **Audit** shows logins and the actions you took.

## 5. Licensing
Without an entitlement, tenants run on Community limits. To issue one, see the README section on
licensing and entitlements. Keep the private key offline and put only the public key in
`ENTITLEMENT_PUBLIC_KEYS`.
