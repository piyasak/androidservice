# Runbook: backup and restore

What holds state:

| Data | Where | Back up? |
|---|---|---|
| PostgreSQL `droidfleet` | `pg-data` volume or your DB server | **Yes**: users, tenants, devices, workflows, runs, audit, encrypted secrets |
| Artifacts (screenshots, APKs, logs) | `ARTIFACT_DIR` (`cp-data` volume, `/data/artifacts`) | **Yes** |
| `SECRETS_KEY`, `JWT_SECRET` | `.env` / secret store | **Yes, separately and encrypted**. Without `SECRETS_KEY`, stored secrets cannot be decrypted. |
| NATS JetStream | `nats-data` / `NATS_DATA_DIR` | No. The outbox in PostgreSQL is the source of truth, and undelivered messages are re-published. |
| Worker credential | worker `CREDENTIAL_FILE` | Optional. A lost credential means revoke and re-enroll. |

RPO/RTO have **not** been measured. The PRD requires documenting them before any paid SLA. The
restore drill below is the way to measure them.

The Compose superuser is `POSTGRES_USER` (`droidfleet_admin`). The application role `droidfleet`
is deliberately not a superuser.

## Backup (Compose)
```bash
TS=$(date -u +%Y%m%dT%H%M%SZ)
docker compose -f infra/compose/docker-compose.yml --env-file .env exec -T postgres \
  pg_dump -U droidfleet_admin -d droidfleet -Fc > backup/droidfleet-$TS.dump
docker run --rm -v droidfleet_cp-data:/data:ro -v "$PWD/backup:/b" alpine:3.22 \
  tar -C /data -czf /b/artifacts-$TS.tgz artifacts
sha256sum backup/*-$TS.* > backup/SHA256SUMS-$TS
```
Store the backups off-host and encrypted. Back up `.env` (or the secret-store entries) through a
separate channel.

## Restore
```bash
docker compose -f infra/compose/docker-compose.yml --env-file .env stop controlplane worker-mock
docker compose -f infra/compose/docker-compose.yml --env-file .env exec -T postgres \
  psql -U droidfleet_admin -d postgres -c "DROP DATABASE droidfleet WITH (FORCE)" -c "CREATE DATABASE droidfleet OWNER droidfleet"
docker compose -f infra/compose/docker-compose.yml --env-file .env exec -T postgres \
  pg_restore -U droidfleet_admin -d droidfleet --no-owner --role=droidfleet < backup/droidfleet-<TS>.dump
docker run --rm -v droidfleet_cp-data:/data -v "$PWD/backup:/b:ro" alpine:3.22 \
  tar -C /data -xzf /b/artifacts-<TS>.tgz
docker compose -f infra/compose/docker-compose.yml --env-file .env up -d controlplane worker-mock
```
The restore is destructive: it replaces the live database. Confirm the target and take a fresh
backup of the current state first.

After restore:
- `/readyz` returns 200. Log in, then check that **Audit** ends at the backup time.
- Secrets decrypt: run a workflow that uses `type_secret` (a list in **Catalog → Secrets** alone does not prove the key matches).
- Workers re-heartbeat. Devices created after the backup appear in worker inventory but not in the DB:
  the reconciler reports them, and an operator removes them on the worker.

## Restore drill (quarterly, and before a paid SLA)
Restore the latest backup into a scratch database or stack and run `./scripts/smoke.sh`. Record
the time taken (RTO) and the age of the backup (RPO) in `PROGRESS.md` or the ops log.

### Drill record
- 2026-12-09, local Compose stack, non-destructive variant (restored into a scratch database
  `droidfleet_restore` instead of replacing `droidfleet`). `pg_dump -Fc` (126 KB) plus an artifact
  tarball, then `pg_restore`, took 1.53 s in total. Row counts matched exactly: 2 devices, 2 runs,
  17 audit events, 4 artifacts, 2 secrets, 1 migration. `FORCE ROW LEVEL SECURITY` was preserved,
  and `droidfleet` stayed NOBYPASSRLS. The drill found and fixed a wrong superuser name in this
  runbook. **Not yet done:** booting a control plane on the restored database and running the
  smoke test against it.
