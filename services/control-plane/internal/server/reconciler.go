package server

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/robfig/cron/v3"
)

// raiseAlert opens an alert unless an unresolved one with the same dedupe key exists.
func (s *Server) raiseAlert(ctx context.Context, tx pgx.Tx, tenantID, severity, kind, subjectType, subjectID, msg string) error {
	key := kind + ":" + subjectID
	tag, err := tx.Exec(ctx, `INSERT INTO alerts(tenant_id, severity, kind, subject_type, subject_id, message, dedupe_key) VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id, dedupe_key) WHERE status <> 'resolved' DO NOTHING`, tenantID, severity, kind, subjectType, subjectID, trunc(msg, 500), key)
	if err == nil && tag.RowsAffected() == 1 {
		s.publishEvent(tenantID, "alert.created", subjectID, map[string]any{"kind": kind, "severity": severity, "message": msg})
	}
	return err
}

const (
	maxAutoRestarts = 3
	restartWindow   = 10 * time.Minute
)

// reconcile runs on one replica at a time (advisory lock): heartbeat loss, lease expiry, recovery, gauges.
func (s *Server) reconcile(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(727002)`).Scan(&got); err != nil || !got {
			return err
		}
		// 1. Heartbeat loss: workers go offline; their devices become unknown (never falsely "stopped").
		rows, err := tx.Query(ctx, `UPDATE workers SET status='offline' WHERE status='online' AND last_heartbeat_at < now() - make_interval(secs => $1)
			RETURNING id::text, tenant_id::text, name`, s.cfg.HeartbeatTimeout.Seconds())
		if err != nil {
			return err
		}
		type wk struct{ id, tenant, name string }
		var offline []wk
		for rows.Next() {
			var w wk
			_ = rows.Scan(&w.id, &w.tenant, &w.name)
			offline = append(offline, w)
		}
		rows.Close()
		for _, w := range offline {
			if _, err := tx.Exec(ctx, `UPDATE devices SET state='unknown', last_error='worker heartbeat lost', state_changed_at=now()
				WHERE worker_id=$1 AND deleted_at IS NULL AND state NOT IN ('deleted','unknown')`, w.id); err != nil {
				return err
			}
			if err := s.raiseAlert(ctx, tx, w.tenant, "critical", "worker_offline", "worker", w.id, fmt.Sprintf("Worker %s stopped sending heartbeats", w.name)); err != nil {
				return err
			}
			s.publishEvent(w.tenant, "worker.updated", w.id, map[string]any{"status": "offline"})
		}
		// 2. Expired operation leases.
		orows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, kind, idempotent, attempts, max_attempts, device_id::text, payload, coalesce(worker_id::text,'')
			FROM operations WHERE status='running' AND lease_expires_at < now() FOR UPDATE SKIP LOCKED LIMIT 200`)
		if err != nil {
			return err
		}
		type exp struct {
			id, tenant, kind, worker string
			idem                     bool
			att, max                 int
			dev                      *string
			payload                  []byte
		}
		var expired []exp
		for orows.Next() {
			var e exp
			_ = orows.Scan(&e.id, &e.tenant, &e.kind, &e.idem, &e.att, &e.max, &e.dev, &e.payload, &e.worker)
			expired = append(expired, e)
		}
		orows.Close()
		for _, e := range expired {
			if e.idem && e.att < e.max {
				s.metrics.leaseExpiry.WithLabelValues("requeued").Inc()
				if _, err := tx.Exec(ctx, `UPDATE operations SET status='queued', lease_expires_at=NULL, not_before=now()+make_interval(secs => $2), error_code='lease_expired' WHERE id=$1`, e.id, backoff(e.att).Seconds()); err != nil {
					return err
				}
				wake, _ := json.Marshal(map[string]string{"worker_id": e.worker, "operation_id": e.id})
				if _, err := tx.Exec(ctx, `INSERT INTO outbox(subject, payload) VALUES ($1,$2)`, "df.jobs."+e.worker, wake); err != nil {
					return err
				}
				continue
			}
			// Non-idempotent work (workflow runs) or exhausted retries: never silently re-run unsafe effects.
			s.metrics.leaseExpiry.WithLabelValues("needs_reconciliation").Inc()
			if _, err := tx.Exec(ctx, `UPDATE operations SET status='needs_reconciliation', finished_at=now(), error_code='lease_expired',
				error_message='worker stopped renewing the lease; effects unknown' WHERE id=$1`, e.id); err != nil {
				return err
			}
			if e.kind == contracts.OpRunExecute {
				var p contracts.RunPayload
				_ = json.Unmarshal(e.payload, &p)
				if _, err := tx.Exec(ctx, `UPDATE run_devices SET status='needs_reconciliation', error='lease expired during execution; verify device state before retrying', finished_at=now() WHERE id=$1`, p.RunDeviceID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE device_leases SET released_at=now() WHERE id=$1 AND released_at IS NULL`, p.LeaseID); err != nil {
					return err
				}
				if err := s.aggregateRun(ctx, tx, p.RunID); err != nil {
					return err
				}
			} else if e.dev != nil {
				if _, err := s.setDeviceState(ctx, tx, e.tenant, *e.dev, adapters.StateError, "operation "+e.kind+" lease expired", nil); err != nil {
					return err
				}
			}
			if err := s.raiseAlert(ctx, tx, e.tenant, "warning", "needs_reconciliation", "operation", e.id, "Operation "+e.kind+" lost its lease and needs manual reconciliation"); err != nil {
				return err
			}
		}
		// 3. Expired device leases (holder vanished).
		if _, err := tx.Exec(ctx, `UPDATE device_leases SET released_at=now() WHERE released_at IS NULL AND expires_at < now()`); err != nil {
			return err
		}
		// 4. Recovery: bounded automatic restarts, then quarantine + alert (F12).
		drows, err := tx.Query(ctx, `SELECT d.id::text, d.tenant_id::text, d.name, d.worker_id::text, d.restart_count, d.restart_window_start
			FROM devices d JOIN workers w ON w.id=d.worker_id WHERE d.state='error' AND d.desired_state='running' AND NOT d.quarantined
			AND d.deleted_at IS NULL AND w.status='online' AND NOT EXISTS (SELECT 1 FROM operations o WHERE o.device_id=d.id AND o.status IN ('queued','running'))
			FOR UPDATE OF d SKIP LOCKED LIMIT 100`)
		if err != nil {
			return err
		}
		type dv struct {
			id, tenant, name, worker string
			count                    int
			window                   *time.Time
		}
		var failing []dv
		for drows.Next() {
			var d dv
			_ = drows.Scan(&d.id, &d.tenant, &d.name, &d.worker, &d.count, &d.window)
			failing = append(failing, d)
		}
		drows.Close()
		for _, d := range failing {
			if d.window == nil || time.Since(*d.window) > restartWindow {
				d.count = 0
			}
			if d.count >= maxAutoRestarts {
				if _, err := tx.Exec(ctx, `UPDATE devices SET quarantined=true WHERE id=$1`, d.id); err != nil {
					return err
				}
				if err := s.raiseAlert(ctx, tx, d.tenant, "critical", "device_quarantined", "device", d.id,
					fmt.Sprintf("Device %s quarantined after %d failed restarts in %s; manual intervention required", d.name, maxAutoRestarts, restartWindow)); err != nil {
					return err
				}
				s.publishEvent(d.tenant, "device.updated", d.id, map[string]any{"quarantined": true})
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE devices SET restart_count=$2, restart_window_start=CASE WHEN $2=1 THEN now() ELSE restart_window_start END, state='starting' WHERE id=$1`, d.id, d.count+1); err != nil {
				return err
			}
			if _, err := s.enqueueOp(ctx, tx, opSpec{TenantID: d.tenant, Kind: contracts.OpDeviceRestart, WorkerID: d.worker, DeviceID: d.id, Idempotent: true, MaxAttempts: 1, Correlation: "auto-recovery"}); err != nil {
				return err
			}
		}
		// 5. Gauges.
		s.metrics.devices.Reset()
		grows, err := tx.Query(ctx, `SELECT state, engine, count(*) FROM devices WHERE deleted_at IS NULL GROUP BY state, engine`)
		if err != nil {
			return err
		}
		for grows.Next() {
			var st, en string
			var n float64
			_ = grows.Scan(&st, &en, &n)
			s.metrics.devices.WithLabelValues(st, en).Set(n)
		}
		grows.Close()
		s.metrics.workers.Reset()
		wrows, err := tx.Query(ctx, `SELECT status, count(*) FROM workers GROUP BY status`)
		if err != nil {
			return err
		}
		for wrows.Next() {
			var st string
			var n float64
			_ = wrows.Scan(&st, &n)
			s.metrics.workers.WithLabelValues(st).Set(n)
		}
		wrows.Close()
		return nil
	})
}

// ---- scheduler ----

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func nextFire(expr, tz string, after time.Time) (time.Time, error) {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Time{}, fmt.Errorf("unknown timezone %q", tz)
	}
	sched, err := cronParser.Parse(expr)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cron expression: %v", err)
	}
	n := sched.Next(after.In(loc))
	if n.IsZero() {
		return n, fmt.Errorf("cron expression never fires")
	}
	// Guard against overly frequent schedules (minimum one minute is inherent to 5-field cron).
	return n.UTC(), nil
}

// runScheduler fires due schedules. A unique (schedule_id, scheduled_for) index prevents duplicates across
// replicas; missed fires are not back-filled (only the latest due fire runs).
func (s *Server) runScheduler(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, workflow_id::text, cron, timezone, target, concurrency, next_run_at, created_by::text
			FROM schedules WHERE enabled AND next_run_at <= now() ORDER BY next_run_at FOR UPDATE SKIP LOCKED LIMIT 50`)
		if err != nil {
			return err
		}
		type sc struct {
			id, tenant, wf, cron, tz string
			target                   []byte
			conc                     int
			due                      time.Time
			by                       *string
		}
		var due []sc
		for rows.Next() {
			var x sc
			_ = rows.Scan(&x.id, &x.tenant, &x.wf, &x.cron, &x.tz, &x.target, &x.conc, &x.due, &x.by)
			due = append(due, x)
		}
		rows.Close()
		for _, x := range due {
			next, err := nextFire(x.cron, x.tz, time.Now())
			if err != nil {
				_, _ = tx.Exec(ctx, `UPDATE schedules SET enabled=false WHERE id=$1`, x.id)
				continue
			}
			var req createRunReq
			req.WorkflowID, req.Concurrency = x.wf, x.conc
			_ = json.Unmarshal(x.target, &req.Target)
			by := ""
			if x.by != nil {
				by = *x.by
			}
			_, err = tx.Exec(ctx, `SAVEPOINT fire`)
			if err != nil {
				return err
			}
			runID, rerr := s.newRun(ctx, tx, x.tenant, by, "schedule", req, &x.id, &x.due, nil)
			if rerr != nil {
				_, _ = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT fire`)
				_ = s.raiseAlert(ctx, tx, x.tenant, "warning", "schedule_failed", "schedule", x.id, "Scheduled run could not start: "+mapErr(rerr).Message)
			} else {
				_, _ = tx.Exec(ctx, `RELEASE SAVEPOINT fire`)
				_ = s.audit(ctx, tx, x.tenant, "system", "scheduler", "run.create", "run", runID, "success", "", map[string]any{"schedule_id": x.id})
			}
			if _, err := tx.Exec(ctx, `UPDATE schedules SET next_run_at=$2, last_run_at=now() WHERE id=$1`, x.id, next); err != nil {
				return err
			}
		}
		return nil
	})
}

// recordUsage accumulates device-minutes for running devices (metered usage, PRD F14).
func (s *Server) recordUsage(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(727004)`).Scan(&got); err != nil || !got {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO usage_records(tenant_id, metric, period_start, quantity)
			SELECT tenant_id, 'device_minutes', current_date, count(*) FROM devices WHERE state='running' AND deleted_at IS NULL GROUP BY tenant_id
			ON CONFLICT (tenant_id, metric, period_start) DO UPDATE SET quantity = usage_records.quantity + EXCLUDED.quantity, updated_at=now()`)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO usage_records(tenant_id, metric, period_start, quantity)
			SELECT tenant_id, 'peak_devices', current_date, count(*) FROM devices WHERE deleted_at IS NULL GROUP BY tenant_id
			ON CONFLICT (tenant_id, metric, period_start) DO UPDATE SET quantity = greatest(usage_records.quantity, EXCLUDED.quantity), updated_at=now()`)
		return err
	})
}

// enforceRetention deletes expired artifacts (configurable per tenant) and old idempotency keys.
func (s *Server) enforceRetention(ctx context.Context) error {
	var keys []string
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM artifacts WHERE expires_at IS NOT NULL AND expires_at < now() RETURNING storage_key`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			_ = rows.Scan(&k)
			keys = append(keys, k)
		}
		rows.Close()
		_, err = tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours'`)
		return err
	})
	for _, k := range keys {
		_ = s.store.Delete(k)
	}
	return err
}
