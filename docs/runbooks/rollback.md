# Runbook: rollback

Pick the path by answering one question: **did the failed release add a migration?** To check,
compare `SELECT version FROM schema_migrations ORDER BY version` with the previous release's
`db/migrations`.

## A. No new migration: redeploy the previous version
```bash
git checkout <previous-tag>
docker compose -f infra/compose/docker-compose.yml --env-file .env build controlplane worker-mock
docker compose -f infra/compose/docker-compose.yml --env-file .env up -d controlplane worker-mock
```
For binaries, point the `current` symlink back to the previous version and restart. Workers are
backward compatible within a minor version. Roll them back only if the worker itself changed.

## B. A migration ran: restore the pre-deploy backup
Migrations are forward-only. Running an older binary against a newer schema is unsupported.
1. Stop writers with `docker compose ... stop controlplane worker-mock` (or stop the systemd units).
2. Restore the database and the artifact volume from the backup taken in deploy pre-flight
   ([backup-restore.md](backup-restore.md)).
3. Deploy the previous version (path A).
4. Data written between the backup and the rollback is lost: runs, audit entries and artifacts.
   Export the audit log for that window **before** restoring if you can:
   `GET /api/v1/audit` (auditor role).

## After a rollback
- Runs that were in flight show `needs_reconciliation` or `failed`. Retry them deliberately from **Runs**.
- Devices may be `unknown` until their workers heartbeat. The reconciler converges observed
  state, and you should confirm via **Devices**.
- Write an incident note: the release, the symptom, which path you took, and any data-loss window.
