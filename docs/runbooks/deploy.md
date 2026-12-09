# Runbook: deploy / upgrade

> External or production deployment requires explicit approval from the system owner. This runbook
> describes the procedure; it does not authorize running it.

## Pre-flight
1. The release commit is green: `make test-race`, `make web-test`, `make e2e` against staging, and
   `./scripts/smoke.sh`.
2. Read the release notes for new migrations in `db/migrations`. Migrations are append-only and
   apply automatically at control-plane start.
3. **Take a backup** ([backup-restore.md](backup-restore.md)). It is the only rollback path once a
   migration has run.
4. Record the currently running image tags or binary versions (`GET /healthz` returns `version`).

## Compose
```bash
git fetch && git checkout <release-tag>
docker compose -f infra/compose/docker-compose.yml --env-file .env build controlplane worker-mock
docker compose -f infra/compose/docker-compose.yml --env-file .env up -d controlplane
curl -fsS http://127.0.0.1:8080/readyz && curl -fsS http://127.0.0.1:8080/healthz
docker compose -f infra/compose/docker-compose.yml --env-file .env up -d worker-mock
```

## Binaries / systemd
1. Install the new binaries next to the old ones (`/opt/droidfleet/<version>/`) and switch the
   `current` symlink.
2. Run `systemctl restart droidfleet-controlplane`, then watch the logs for `migrations applied` and `control plane listening`.
3. Roll workers one host at a time:
   **Workers → Drain** the host, wait until it has no running operations, upgrade the binary, restart it,
   then **Undrain**.

## Behaviour during the upgrade
- In-flight operations keep their leases. If the control plane is down longer than the lease,
  idempotent operations are requeued; non-idempotent workflow runs become `needs_reconciliation`
  and show up in **Runs** for an operator decision. Nothing is silently re-executed.
- Workers retry heartbeats with backoff. Devices on a worker that misses heartbeats become `unknown`.

## Post-deploy checks
- `/readyz` is 200, and Prometheus shows `DroidFleetControlPlaneDown` cleared.
- Every worker is online, and the **Dashboard** shows no new alerts.
- `./scripts/smoke.sh` passes on staging, or a manual run of a known-good workflow succeeds in production.
- If anything fails, see [rollback.md](rollback.md).
