# Runbook: clean install

Scope: a single-node install of the control plane, PostgreSQL and NATS, plus one or more worker
hosts. Two paths are covered: Docker Compose (recommended) and bare binaries.

## 0. Before you start
- Use a Linux x86-64 host for the control plane (2+ vCPU, 4 GB RAM, SSD).
- Decide on TLS. The control plane speaks plain HTTP on 127.0.0.1:8080, so terminate TLS at a reverse proxy
  (Caddy, nginx) on the same host. Do not publish 8080 directly.
- Decide on auth: `AUTH_MODE=local` (argon2id passwords, no MFA) or `AUTH_MODE=supabase`.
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
With `SEED_DEMO=false` there are no users yet. Create the first owner with `AUTH_MODE=supabase`,
or start once with `SEED_DEMO=true`, create real users under **Settings → Users**, remove the demo
memberships, and restart with `SEED_DEMO=false`. A dedicated bootstrap CLI is a tracked gap.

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
