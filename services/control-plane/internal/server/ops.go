package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
)

type opSpec struct {
	TenantID    string
	Kind        string
	WorkerID    string
	DeviceID    string
	Payload     any
	Idempotent  bool
	MaxAttempts int
	CreatedBy   string
	Correlation string
}

// enqueueOp inserts an operation and its outbox wake-up in the caller's transaction (transactional outbox).
func (s *Server) enqueueOp(ctx context.Context, tx pgx.Tx, o opSpec) (string, error) {
	if o.MaxAttempts == 0 {
		o.MaxAttempts = 3
	}
	payload, err := json.Marshal(o.Payload)
	if err != nil {
		return "", err
	}
	var createdBy any
	if isUUID(o.CreatedBy) {
		createdBy = o.CreatedBy
	}
	var dev any
	if o.DeviceID != "" {
		dev = o.DeviceID
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO operations(tenant_id, kind, worker_id, device_id, payload, idempotent, max_attempts, created_by, correlation_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id::text`, o.TenantID, o.Kind, o.WorkerID, dev, payload, o.Idempotent, o.MaxAttempts, createdBy, o.Correlation).Scan(&id)
	if err != nil {
		return "", err
	}
	wake, _ := json.Marshal(map[string]string{"worker_id": o.WorkerID, "operation_id": id})
	if _, err := tx.Exec(ctx, `INSERT INTO outbox(subject, payload) VALUES ($1, $2)`, "df.jobs."+o.WorkerID, wake); err != nil {
		return "", err
	}
	return id, nil
}

// relayOutbox publishes pending outbox rows to JetStream (msg id = outbox msg_id, so re-publication is de-duplicated).
func (s *Server) relayOutbox(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, msg_id::text, subject, payload::text FROM outbox WHERE published_at IS NULL ORDER BY id LIMIT 200 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type row struct {
			id                   int64
			msgID, subj, payload string
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.msgID, &r.subj, &r.payload); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		rows.Close()
		var done []int64
		for _, r := range batch {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := s.bus.PublishDurable(pctx, r.subj, r.msgID, []byte(r.payload))
			cancel()
			if err != nil {
				break // retry later; rows stay unpublished
			}
			done = append(done, r.id)
		}
		if len(done) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE outbox SET published_at=now() WHERE id = ANY($1)`, done); err != nil {
				return err
			}
		}
		var pending float64
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE published_at IS NULL`).Scan(&pending)
		s.metrics.outbox.Set(pending - float64(len(done)))
		_, _ = tx.Exec(ctx, `DELETE FROM outbox WHERE published_at < now() - interval '1 day'`)
		return nil
	})
}

// claimOp atomically claims the oldest runnable operation for a worker.
func (s *Server) claimOp(ctx context.Context, w workerCtx) (*contracts.Operation, error) {
	var op *contracts.Operation
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		var o contracts.Operation
		var payload []byte
		var dev, engine *string
		var tenantID string
		err := tx.QueryRow(ctx, `UPDATE operations SET status='running', attempts=attempts+1, fencing_token=nextval('fencing_seq'),
				lease_expires_at=now()+make_interval(secs => $2), claimed_at=now(), updated_at=now()
			WHERE id = (SELECT id FROM operations WHERE worker_id=$1 AND tenant_id=$3 AND status='queued' AND not_before<=now()
				ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
			RETURNING id::text, kind, device_id::text, fencing_token, attempts, lease_expires_at, correlation_id, payload, tenant_id::text,
				(SELECT engine FROM devices d WHERE d.id=operations.device_id)`,
			w.ID, s.cfg.OperationLease.Seconds(), w.TenantID).Scan(&o.ID, &o.Kind, &dev, &o.FencingToken, &o.Attempt, &o.LeaseExpires, &o.CorrelationID, &payload, &tenantID, &engine)
		if err != nil {
			if err == pgx.ErrNoRows {
				return nil
			}
			return err
		}
		if dev != nil {
			o.DeviceID = *dev
		}
		if engine != nil {
			o.Engine = *engine
		}
		o.Payload = payload
		if o.Kind == contracts.OpRunExecute {
			if _, err := tx.Exec(ctx, `UPDATE run_devices SET status='running', started_at=coalesce(started_at, now()) WHERE operation_id=$1 AND status='queued'`, o.ID); err != nil {
				return err
			}
		}
		op = &o
		return nil
	})
	if op != nil {
		s.publishEvent(w.TenantID, "operation.updated", op.ID, map[string]any{"status": "running", "kind": op.Kind, "device_id": op.DeviceID})
	}
	return op, err
}

func backoff(attempt int) time.Duration {
	d := time.Duration(math.Pow(2, float64(attempt))) * time.Second
	if d > time.Minute {
		d = time.Minute
	}
	return d
}

func retryable(code string) bool {
	switch adapters.ErrorCode(code) {
	case adapters.CodeUnavailable, adapters.CodeTimeout, adapters.CodeInternal, "":
		return true
	}
	return false
}

type opRow struct {
	ID, TenantID, Kind, Status, WorkerID string
	DeviceID                             *string
	Payload                              []byte
	Idempotent                           bool
	Attempts, MaxAttempts                int
	Fencing                              int64
	CreatedAt                            time.Time
}

func loadOpForUpdate(ctx context.Context, tx pgx.Tx, id string) (opRow, error) {
	var o opRow
	err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, kind, status, coalesce(worker_id::text,''), device_id::text, payload, idempotent, attempts, max_attempts, fencing_token, created_at
		FROM operations WHERE id=$1 FOR UPDATE`, id).Scan(&o.ID, &o.TenantID, &o.Kind, &o.Status, &o.WorkerID, &o.DeviceID, &o.Payload, &o.Idempotent, &o.Attempts, &o.MaxAttempts, &o.Fencing, &o.CreatedAt)
	return o, err
}

// completeOp applies a worker's completion. Stale fencing tokens are rejected (409).
func (s *Server) completeOp(ctx context.Context, w workerCtx, opID string, req contracts.CompleteRequest) error {
	var tenantEvents []func()
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		o, err := loadOpForUpdate(ctx, tx, opID)
		if err != nil {
			return errNotFound
		}
		if o.WorkerID != w.ID || o.TenantID != w.TenantID {
			return errNotFound
		}
		if o.Status != "running" || o.Fencing != req.FencingToken {
			return conflict("stale_fencing_token", "operation lease is no longer held by this claim")
		}
		if req.Status != "succeeded" && req.Status != "failed" {
			return badRequest("status must be succeeded or failed")
		}
		result := req.Result
		if len(result) == 0 {
			result = json.RawMessage("{}")
		}
		if req.Status == "failed" && o.Idempotent && o.Attempts < o.MaxAttempts && retryable(req.ErrorCode) {
			_, err := tx.Exec(ctx, `UPDATE operations SET status='queued', not_before=now()+make_interval(secs => $2), error_code=$3, error_message=$4,
				lease_expires_at=NULL, updated_at=now() WHERE id=$1`, o.ID, backoff(o.Attempts).Seconds(), req.ErrorCode, trunc(req.ErrorMessage, 1000))
			if err != nil {
				return err
			}
			wake, _ := json.Marshal(map[string]string{"worker_id": o.WorkerID, "operation_id": o.ID})
			_, err = tx.Exec(ctx, `INSERT INTO outbox(subject, payload) VALUES ($1,$2)`, "df.jobs."+o.WorkerID, wake)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE operations SET status=$2, result=$3, error_code=$4, error_message=$5, finished_at=now(), updated_at=now(), lease_expires_at=NULL WHERE id=$1`,
			o.ID, req.Status, result, req.ErrorCode, trunc(req.ErrorMessage, 1000)); err != nil {
			return err
		}
		s.metrics.ops.WithLabelValues(o.Kind, req.Status).Inc()
		s.metrics.opLatency.WithLabelValues(o.Kind).Observe(time.Since(o.CreatedAt).Seconds())
		evs, err := s.applyOpEffects(ctx, tx, o, req)
		tenantEvents = evs
		return err
	})
	if err == nil {
		s.publishEvent(w.TenantID, "operation.updated", opID, map[string]any{"status": req.Status})
		for _, f := range tenantEvents {
			f()
		}
	}
	return err
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// setDeviceState updates observed state (and spec when known) and returns an event publisher.
func (s *Server) setDeviceState(ctx context.Context, tx pgx.Tx, tenantID, deviceID, state, lastErr string, observed *adapters.Observed) (func(), error) {
	var spec any
	if observed != nil && observed.Spec.Width > 0 {
		spec, _ = json.Marshal(observed.Spec)
	}
	_, err := tx.Exec(ctx, `UPDATE devices SET state=$3, last_error=$4, observed_spec=coalesce($5::jsonb, observed_spec),
		state_changed_at=CASE WHEN state<>$3 THEN now() ELSE state_changed_at END, updated_at=now(),
		deleted_at=CASE WHEN $3='deleted' THEN now() ELSE deleted_at END
		WHERE id=$1 AND tenant_id=$2`, deviceID, tenantID, state, trunc(lastErr, 1000), spec)
	return func() {
		s.publishEvent(tenantID, "device.updated", deviceID, map[string]any{"state": state, "last_error": lastErr})
	}, err
}

func (s *Server) applyOpEffects(ctx context.Context, tx pgx.Tx, o opRow, req contracts.CompleteRequest) ([]func(), error) {
	var evs []func()
	ok := req.Status == "succeeded"
	dev := ""
	if o.DeviceID != nil {
		dev = *o.DeviceID
	}
	errMsg := ""
	if !ok {
		errMsg = fmt.Sprintf("%s: %s", req.ErrorCode, req.ErrorMessage)
	}
	state := func(okState string) error {
		st := okState
		if !ok {
			st = adapters.StateError
		}
		ev, err := s.setDeviceState(ctx, tx, o.TenantID, dev, st, errMsg, req.Observed)
		evs = append(evs, ev)
		return err
	}
	switch o.Kind {
	case contracts.OpDeviceCreate:
		if err := state(adapters.StateStopped); err != nil {
			return evs, err
		}
		if ok {
			var desired string
			var worker string
			if err := tx.QueryRow(ctx, `SELECT desired_state, coalesce(worker_id::text,'') FROM devices WHERE id=$1`, dev).Scan(&desired, &worker); err != nil {
				return evs, err
			}
			if desired == "running" && worker != "" {
				if _, err := s.enqueueOp(ctx, tx, opSpec{TenantID: o.TenantID, Kind: contracts.OpDeviceStart, WorkerID: worker, DeviceID: dev, Idempotent: true}); err != nil {
					return evs, err
				}
				if _, err := tx.Exec(ctx, `UPDATE devices SET state='starting' WHERE id=$1`, dev); err != nil {
					return evs, err
				}
			}
		}
	case contracts.OpDeviceStart, contracts.OpDeviceRestart:
		if ok {
			if _, err := tx.Exec(ctx, `UPDATE devices SET restart_count=0 WHERE id=$1 AND restart_window_start < now()-interval '10 minutes'`, dev); err != nil {
				return evs, err
			}
			// The adapters reset conditions at start.
			if _, err := tx.Exec(ctx, `UPDATE devices SET conditions='{}' WHERE id=$1`, dev); err != nil {
				return evs, err
			}
		}
		return evs, state(adapters.StateRunning)
	case contracts.OpDeviceStop:
		if ok {
			if _, err := tx.Exec(ctx, `UPDATE devices SET conditions='{}' WHERE id=$1`, dev); err != nil {
				return evs, err
			}
		}
		return evs, state(adapters.StateStopped)
	case contracts.OpSetConditions:
		if !ok {
			return evs, nil
		}
		var p contracts.ConditionsPayload
		if err := json.Unmarshal(o.Payload, &p); err != nil {
			return evs, err
		}
		var cur adapters.Conditions
		var b []byte
		if err := tx.QueryRow(ctx, `SELECT conditions FROM devices WHERE id=$1 FOR UPDATE`, dev).Scan(&b); err != nil {
			return evs, err
		}
		if err := json.Unmarshal(b, &cur); err != nil {
			return evs, err
		}
		next := cur.Merge(p.Conditions)
		nb, err := json.Marshal(next)
		if err != nil {
			return evs, err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET conditions=$2, updated_at=now() WHERE id=$1`, dev, nb); err != nil {
			return evs, err
		}
		evs = append(evs, func() { s.publishEvent(o.TenantID, "device.updated", dev, map[string]any{"conditions": next}) })
		return evs, nil
	case contracts.OpDeviceDelete:
		if ok {
			if _, err := tx.Exec(ctx, `UPDATE device_leases SET released_at=now() WHERE device_id=$1 AND released_at IS NULL`, dev); err != nil {
				return evs, err
			}
		}
		return evs, state(adapters.StateDeleted)
	case contracts.OpRestore:
		return evs, state(adapters.StateStopped)
	case contracts.OpAppInstall:
		var p contracts.AppPayload
		_ = json.Unmarshal(o.Payload, &p)
		st := "installed"
		if !ok {
			st = "failed"
		}
		_, err := tx.Exec(ctx, `INSERT INTO device_apps(tenant_id, device_id, app_id, status, error) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (device_id, app_id) DO UPDATE SET status=EXCLUDED.status, error=EXCLUDED.error, updated_at=now()`, o.TenantID, dev, p.AppID, st, trunc(errMsg, 500))
		evs = append(evs, func() {
			s.publishEvent(o.TenantID, "device.updated", dev, map[string]any{"app": p.PackageName, "status": st})
		})
		return evs, err
	case contracts.OpSnapshot:
		var p struct {
			SnapshotID string `json:"snapshot_id"`
		}
		_ = json.Unmarshal(o.Payload, &p)
		st := "ready"
		if !ok {
			st = "failed"
		}
		_, err := tx.Exec(ctx, `UPDATE snapshots SET status=$2 WHERE id=$1`, p.SnapshotID, st)
		return evs, err
	case contracts.OpRunExecute:
		ev, err := s.finishRunDevice(ctx, tx, o, req)
		evs = append(evs, ev...)
		return evs, err
	}
	return evs, nil
}

// waitOp polls an operation until it finishes or the timeout elapses (synchronous API helpers).
func (s *Server) waitOp(ctx context.Context, tenantID, opID string, timeout time.Duration) (status string, result json.RawMessage, errMsg string, err error) {
	deadline := time.Now().Add(timeout)
	for {
		err = s.db.Tenant(ctx, tenantID, func(tx pgx.Tx) error {
			var code string
			return tx.QueryRow(ctx, `SELECT status, result::text, error_code, error_message FROM operations WHERE id=$1`, opID).Scan(&status, &result, &code, &errMsg)
		})
		if err != nil {
			return
		}
		if status == "succeeded" || status == "failed" || status == "cancelled" || status == "needs_reconciliation" {
			return
		}
		if time.Now().After(deadline) {
			return status, nil, "", errf(504, "timeout", "operation did not complete in time")
		}
		select {
		case <-ctx.Done():
			return status, nil, "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
