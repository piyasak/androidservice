# Runbook: worker offline (alert `DroidFleetWorkerOffline`)

## What the system already did
- After heartbeats stop for `HEARTBEAT_TIMEOUT` (default 30s), the worker is marked `offline` and its devices become
  `unknown`. The scheduler places no new work on it.
- Operations claimed by that worker keep their lease until it expires. Then:
  - idempotent operations (start, stop, install, …) are **requeued**;
  - non-idempotent workflow runs become **`needs_reconciliation`**. They are never silently re-run.
- An alert is raised in **Alerts** and in Prometheus.

## Triage
1. **Workers → (worker)**: check the last heartbeat, version and last-reported resources (disk full? memory?).
2. On the host, as an administrator:
   ```bash
   systemctl status droidfleet-worker
   journalctl -u droidfleet-worker --since "-30 min"
   df -h /var/lib/droidfleet ; free -m
   curl -fsS "$CONTROL_PLANE_URL/readyz"       # can the host reach the control plane?
   ```
3. Common causes:
   - The process crashed. Restart it, and attach the logs to the incident.
   - The disk is full. Free space (old snapshots, logs), then restart.
   - Network or TLS problems reaching the control plane.
   - The credential was revoked (`401` in the worker logs). Re-enroll with a new token.

## Recover
- Once the worker heartbeats again, devices reconcile from its inventory and leave the `unknown` state.
- **Runs → (run)**: devices in `needs_reconciliation`. Inspect each device's last step and either retry
  (from **Runs → Retry**) or accept the failure. Steps after the last reported one may or may not
  have run on the device.
- If the host will stay down, choose **Workers → Drain** (or **Revoke** if it is compromised). Recreate the needed
  devices on other workers, or from snapshots where the engine supports them.
- Resolve the alert with a note.

## Escalate
- More than one worker offline at once suggests a control-plane, network or NATS problem. Check
  `DroidFleetControlPlaneDown`, `DroidFleetOutboxBacklog` and the control-plane logs.
- A suspected host compromise: revoke the worker credential at once, rotate any secrets used in
  workflows on that host, and preserve the host for investigation.
