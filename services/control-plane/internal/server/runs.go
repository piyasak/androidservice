package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
)

// RunTarget selects devices for a run.
type RunTarget struct {
	DeviceIDs []string          `json:"device_ids,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

type createRunReq struct {
	WorkflowID  string         `json:"workflow_id"`
	Version     int            `json:"version,omitempty"`
	Target      RunTarget      `json:"target"`
	Concurrency int            `json:"concurrency"`
	Inputs      map[string]any `json:"inputs"`
}

// newRun creates a run and its run_devices. Shared by the API, retries and the scheduler.
func (s *Server) newRun(ctx context.Context, tx pgx.Tx, tenantID, userID, trigger string, req createRunReq, scheduleID *string, scheduledFor *time.Time, retryOf *string) (string, error) {
	if req.Concurrency <= 0 {
		req.Concurrency = 1
	}
	if req.Concurrency > 100 {
		return "", badRequest("concurrency must be 1..100")
	}
	var verID string
	var gj []byte
	q := `SELECT id::text, graph FROM workflow_versions WHERE workflow_id=$1 AND tenant_id=$2 AND status='published' ORDER BY version DESC LIMIT 1`
	args := []any{req.WorkflowID, tenantID}
	if req.Version > 0 {
		q = `SELECT id::text, graph FROM workflow_versions WHERE workflow_id=$1 AND tenant_id=$2 AND status='published' AND version=$3`
		args = append(args, req.Version)
	}
	if err := tx.QueryRow(ctx, q, args...).Scan(&verID, &gj); err != nil {
		return "", unprocessable("no_published_version", "workflow has no published version (publish a validated version first)", nil)
	}
	g, err := workflow.Parse(gj)
	if err != nil {
		return "", err
	}
	inputs, issues := workflow.ResolveInputs(g, req.Inputs)
	if len(issues) > 0 {
		return "", unprocessable("invalid_inputs", "run inputs invalid", issues)
	}
	var devIDs []string
	switch {
	case len(req.Target.DeviceIDs) > 0:
		for _, d := range req.Target.DeviceIDs {
			if !isUUID(d) {
				return "", badRequest("invalid device id")
			}
		}
		rows, err := tx.Query(ctx, `SELECT id::text FROM devices WHERE tenant_id=$1 AND id = ANY($2::uuid[]) AND deleted_at IS NULL`, tenantID, req.Target.DeviceIDs)
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			devIDs = append(devIDs, id)
		}
		rows.Close()
		if len(devIDs) != len(uniq(req.Target.DeviceIDs)) {
			return "", badRequest("one or more devices not found")
		}
	case len(req.Target.Labels) > 0:
		b, _ := json.Marshal(req.Target.Labels)
		rows, err := tx.Query(ctx, `SELECT id::text FROM devices WHERE tenant_id=$1 AND labels @> $2::jsonb AND deleted_at IS NULL AND NOT quarantined ORDER BY name LIMIT 1000`, tenantID, b)
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			devIDs = append(devIDs, id)
		}
		rows.Close()
	default:
		return "", badRequest("target.device_ids or target.labels required")
	}
	if len(devIDs) == 0 {
		return "", unprocessable("no_devices", "target selects no devices", nil)
	}
	inJSON, _ := json.Marshal(inputs)
	runID := uuid.NewString()
	var uid any
	if isUUID(userID) {
		uid = userID
	}
	tag, err := tx.Exec(ctx, `INSERT INTO runs(id, tenant_id, workflow_id, workflow_version_id, trigger, schedule_id, scheduled_for, retry_of, concurrency, inputs, correlation_id, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT DO NOTHING`, runID, tenantID, req.WorkflowID, verID, trigger, scheduleID, scheduledFor, retryOf,
		req.Concurrency, inJSON, "run-"+runID[:8], uid)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", conflict("duplicate_run", "a run for this schedule fire time already exists")
	}
	for _, d := range devIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO run_devices(tenant_id, run_id, device_id) VALUES ($1,$2,$3)`, tenantID, runID, d); err != nil {
			return "", err
		}
	}
	return runID, nil
}

func uniq(in []string) []string {
	m := map[string]bool{}
	var out []string
	for _, s := range in {
		if !m[s] {
			m[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (s *Server) createRun(c *rc) error {
	var req createRunReq
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if !isUUID(req.WorkflowID) {
		return badRequest("workflow_id required")
	}
	var runID string
	err := c.tx(s, func(tx pgx.Tx) error {
		var err error
		runID, err = s.newRun(c.ctx, tx, c.tenantID, c.user.ID, "manual", req, nil, nil, nil)
		if err != nil {
			return err
		}
		return c.audit(s, tx, "run.create", "run", runID, map[string]any{"workflow_id": req.WorkflowID})
	})
	if err != nil {
		return err
	}
	s.publishEvent(c.tenantID, "run.updated", runID, map[string]any{"status": "queued"})
	return c.json(202, map[string]any{"run_id": runID})
}

func (s *Server) listRuns(c *rc) error {
	p, err := parsePage(c.r)
	if err != nil {
		return err
	}
	args := []any{c.tenantID}
	where := "r.tenant_id=$1"
	if wf := c.r.URL.Query().Get("workflow_id"); wf != "" {
		if !isUUID(wf) {
			return badRequest("invalid workflow_id")
		}
		args = append(args, wf)
		where += " AND r.workflow_id=$2"
	}
	return c.tx(s, func(tx pgx.Tx) error {
		out, err := listJSON(c.ctx, tx, p, `SELECT r.id, r.status, r.trigger, r.workflow_id, w.name AS workflow_name, v.version, r.concurrency, r.correlation_id,
			r.created_at, r.started_at, r.finished_at,
			(SELECT json_object_agg(status, n) FROM (SELECT status, count(*) n FROM run_devices rd WHERE rd.run_id=r.id GROUP BY status) x) AS device_status
			FROM runs r JOIN workflows w ON w.id=r.workflow_id JOIN workflow_versions v ON v.id=r.workflow_version_id WHERE `+where, args...)
		if err != nil {
			return err
		}
		return c.json(200, out)
	})
}

func (s *Server) getRun(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT r.*, w.name AS workflow_name, v.version, v.graph,
			(SELECT coalesce(json_agg(json_build_object('id',rd.id,'device_id',rd.device_id,'device_name',d.name,'is_mock',d.engine='mock','status',rd.status,'error',rd.error,
				'started_at',rd.started_at,'finished_at',rd.finished_at,
				'steps',(SELECT coalesce(json_agg(json_build_object('id',sr.id,'node_id',sr.node_id,'node_type',sr.node_type,'seq',sr.seq,'attempt',sr.attempt,'status',sr.status,
					'output',sr.output,'error',sr.error,'artifact_id',sr.artifact_id,'started_at',sr.started_at,'finished_at',sr.finished_at) ORDER BY sr.seq, sr.attempt),'[]')
					FROM step_runs sr WHERE sr.run_device_id=rd.id)) ORDER BY d.name), '[]')
				FROM run_devices rd JOIN devices d ON d.id=rd.device_id WHERE rd.run_id=r.id) AS devices
			FROM runs r JOIN workflows w ON w.id=r.workflow_id JOIN workflow_versions v ON v.id=r.workflow_version_id WHERE r.id=$1 AND r.tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

func (s *Server) cancelRun(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var workers []string
	err = c.tx(s, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(c.ctx, `SELECT status FROM runs WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, id, c.tenantID).Scan(&status); err != nil {
			return errNotFound
		}
		switch status {
		case "succeeded", "failed", "partial", "cancelled":
			return conflict("run_finished", "run already %s", status)
		}
		if _, err := tx.Exec(c.ctx, `UPDATE runs SET status='cancelling' WHERE id=$1`, id); err != nil {
			return err
		}
		// Pending and not-yet-claimed devices are cancelled immediately and their leases released.
		if _, err := tx.Exec(c.ctx, `UPDATE operations SET status='cancelled', finished_at=now() WHERE id IN
			(SELECT operation_id FROM run_devices WHERE run_id=$1 AND status='queued') AND status='queued'`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE device_leases SET released_at=now() WHERE id IN (SELECT lease_id FROM run_devices WHERE run_id=$1 AND status IN ('pending','queued')) AND released_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE run_devices SET status='cancelled', finished_at=now(), error='cancelled before start' WHERE run_id=$1 AND status IN ('pending','queued')`, id); err != nil {
			return err
		}
		rows, err := tx.Query(c.ctx, `SELECT DISTINCT o.worker_id::text FROM run_devices rd JOIN operations o ON o.id=rd.operation_id WHERE rd.run_id=$1 AND rd.status IN ('running','waiting_approval')`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var w string
			_ = rows.Scan(&w)
			workers = append(workers, w)
		}
		rows.Close()
		if err := s.aggregateRun(c.ctx, tx, id); err != nil {
			return err
		}
		return c.audit(s, tx, "run.cancel", "run", id, nil)
	})
	if err != nil {
		return err
	}
	for _, w := range workers {
		b, _ := json.Marshal(contracts.LinkMessage{Type: "cancel", SessionID: id})
		_ = s.bus.Publish("df.worker."+w+".link", b)
	}
	s.publishEvent(c.tenantID, "run.updated", id, map[string]any{"status": "cancelling"})
	return c.json(202, map[string]any{"run_id": id, "status": "cancelling"})
}

func (s *Server) retryRun(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var newID string
	err = c.tx(s, func(tx pgx.Tx) error {
		var req createRunReq
		var status string
		var inputs []byte
		var ver int
		if err := tx.QueryRow(c.ctx, `SELECT r.workflow_id::text, r.status, r.concurrency, r.inputs, v.version FROM runs r JOIN workflow_versions v ON v.id=r.workflow_version_id
			WHERE r.id=$1 AND r.tenant_id=$2`, id, c.tenantID).Scan(&req.WorkflowID, &status, &req.Concurrency, &inputs, &ver); err != nil {
			return errNotFound
		}
		if status == "queued" || status == "running" || status == "cancelling" {
			return conflict("run_active", "run is still active")
		}
		_ = json.Unmarshal(inputs, &req.Inputs)
		req.Version = ver // retries pin the original immutable version
		rows, err := tx.Query(c.ctx, `SELECT device_id::text FROM run_devices WHERE run_id=$1 AND status IN ('failed','cancelled','needs_reconciliation')`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d string
			_ = rows.Scan(&d)
			req.Target.DeviceIDs = append(req.Target.DeviceIDs, d)
		}
		rows.Close()
		if len(req.Target.DeviceIDs) == 0 {
			return conflict("nothing_to_retry", "no failed devices in this run")
		}
		newID, err = s.newRun(c.ctx, tx, c.tenantID, c.user.ID, "retry", req, nil, nil, &id)
		if err != nil {
			return err
		}
		return c.audit(s, tx, "run.retry", "run", newID, map[string]any{"retry_of": id})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"run_id": newID, "retry_of": id})
}

// dispatchRuns starts pending run-devices within run concurrency and tenant entitlement limits,
// acquiring an exclusive device lease (with fencing token) for each.
func (s *Server) dispatchRuns(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(727003)`).Scan(&got); err != nil || !got {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT r.id::text, r.tenant_id::text, r.concurrency, r.workflow_version_id::text, r.inputs, v.graph,
			(SELECT count(*) FROM run_devices rd WHERE rd.run_id=r.id AND rd.status IN ('queued','running','waiting_approval'))
			FROM runs r JOIN workflow_versions v ON v.id=r.workflow_version_id
			WHERE r.status IN ('queued','running') AND EXISTS (SELECT 1 FROM run_devices rd WHERE rd.run_id=r.id AND rd.status='pending')
			ORDER BY r.created_at LIMIT 100`)
		if err != nil {
			return err
		}
		type runRow struct {
			id, tenant, ver string
			conc, active    int
			inputs, graph   []byte
		}
		var runs []runRow
		for rows.Next() {
			var r runRow
			if err := rows.Scan(&r.id, &r.tenant, &r.conc, &r.ver, &r.inputs, &r.graph, &r.active); err != nil {
				rows.Close()
				return err
			}
			runs = append(runs, r)
		}
		rows.Close()
		tenantActive := map[string]int{}
		for _, r := range runs {
			if _, ok := tenantActive[r.tenant]; !ok {
				var n int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM run_devices WHERE tenant_id=$1 AND status IN ('queued','running','waiting_approval')`, r.tenant).Scan(&n); err != nil {
					return err
				}
				tenantActive[r.tenant] = n
			}
			lim, err := s.limits(ctx, tx, r.tenant)
			if err != nil {
				return err
			}
			slots := r.conc - r.active
			if room := lim.MaxConcurrentRuns - tenantActive[r.tenant]; room < slots {
				slots = room
			}
			if slots <= 0 {
				continue
			}
			var approved []string
			arows, err := tx.Query(ctx, `SELECT DISTINCT package_name FROM apps WHERE tenant_id=$1 AND approved`, r.tenant)
			if err != nil {
				return err
			}
			for arows.Next() {
				var p string
				_ = arows.Scan(&p)
				approved = append(approved, p)
			}
			arows.Close()
			prow, err := tx.Query(ctx, `SELECT rd.id::text, rd.device_id::text, coalesce(d.worker_id::text,''), coalesce(w.status,'offline'), d.quarantined, d.deleted_at IS NOT NULL
				FROM run_devices rd JOIN devices d ON d.id=rd.device_id LEFT JOIN workers w ON w.id=d.worker_id
				WHERE rd.run_id=$1 AND rd.status='pending' ORDER BY d.name LIMIT 200`, r.id)
			if err != nil {
				return err
			}
			type pend struct {
				rdID, dev, worker, wstatus string
				quarantined, deleted       bool
			}
			var pends []pend
			for prow.Next() {
				var p pend
				_ = prow.Scan(&p.rdID, &p.dev, &p.worker, &p.wstatus, &p.quarantined, &p.deleted)
				pends = append(pends, p)
			}
			prow.Close()
			started := false
			for _, p := range pends {
				if slots <= 0 {
					break
				}
				if p.deleted || p.quarantined || p.worker == "" {
					if _, err := tx.Exec(ctx, `UPDATE run_devices SET status='failed', error=$2, finished_at=now() WHERE id=$1`, p.rdID, "device unavailable (deleted, quarantined or unplaced)"); err != nil {
						return err
					}
					continue
				}
				if p.wstatus != "online" {
					continue // wait for the worker; reconciler times out stale runs
				}
				var leaseID string
				var token int64
				err := tx.QueryRow(ctx, `INSERT INTO device_leases(tenant_id, device_id, holder_kind, holder_id, fencing_token, expires_at)
					VALUES ($1,$2,'run_device',$3,nextval('fencing_seq'), now()+interval '5 minutes') ON CONFLICT DO NOTHING RETURNING id::text, fencing_token`,
					r.tenant, p.dev, p.rdID).Scan(&leaseID, &token)
				if err == pgx.ErrNoRows {
					continue // device busy with another run
				}
				if err != nil {
					return err
				}
				payload := contracts.RunPayload{RunID: r.id, RunDeviceID: p.rdID, WorkflowVerID: r.ver, Graph: r.graph, LeaseID: leaseID, LeaseToken: token, ApprovedApps: approved}
				_ = json.Unmarshal(r.inputs, &payload.Inputs)
				opID, err := s.enqueueOp(ctx, tx, opSpec{TenantID: r.tenant, Kind: contracts.OpRunExecute, WorkerID: p.worker, DeviceID: p.dev, Payload: payload,
					Idempotent: false, MaxAttempts: 1, Correlation: "run-" + r.id[:8]})
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE run_devices SET status='queued', operation_id=$2, lease_id=$3 WHERE id=$1`, p.rdID, opID, leaseID); err != nil {
					return err
				}
				slots--
				tenantActive[r.tenant]++
				started = true
			}
			if started {
				if _, err := tx.Exec(ctx, `UPDATE runs SET status='running', started_at=coalesce(started_at, now()) WHERE id=$1 AND status='queued'`, r.id); err != nil {
					return err
				}
				s.publishEvent(r.tenant, "run.updated", r.id, map[string]any{"status": "running"})
			}
			if err := s.aggregateRun(ctx, tx, r.id); err != nil {
				return err
			}
		}
		// Self-heal: finalise any non-terminal run whose devices are all terminal (defence in depth
		// should a completion ever fail to aggregate).
		srows, err := tx.Query(ctx, `SELECT r.id::text FROM runs r WHERE r.status IN ('queued','running','cancelling')
			AND EXISTS (SELECT 1 FROM run_devices rd WHERE rd.run_id=r.id)
			AND NOT EXISTS (SELECT 1 FROM run_devices rd WHERE rd.run_id=r.id AND rd.status IN ('pending','queued','running','waiting_approval'))
			LIMIT 100`)
		if err != nil {
			return err
		}
		var stuck []string
		for srows.Next() {
			var id string
			if err := srows.Scan(&id); err != nil {
				srows.Close()
				return err
			}
			stuck = append(stuck, id)
		}
		srows.Close()
		if err := srows.Err(); err != nil {
			return err
		}
		for _, id := range stuck {
			if err := s.aggregateRun(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// aggregateRun derives the run status from its devices once all are terminal.
func (s *Server) aggregateRun(ctx context.Context, tx pgx.Tx, runID string) error {
	var total, succ, fail, canc, active int
	var status, tenant string
	// Lock the run row first. Concurrent device completions serialise here, and under READ COMMITTED
	// the count below runs with a fresh snapshot taken after the lock is granted, so it sees every
	// completion committed before ours. Without the lock, the last two completions could each see
	// the other as still active and the run would never be finalised.
	if err := tx.QueryRow(ctx, `SELECT status, tenant_id::text FROM runs WHERE id=$1 FOR UPDATE`, runID).Scan(&status, &tenant); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='succeeded'),
		count(*) FILTER (WHERE status IN ('failed','needs_reconciliation')), count(*) FILTER (WHERE status='cancelled'),
		count(*) FILTER (WHERE status IN ('pending','queued','running','waiting_approval'))
		FROM run_devices WHERE run_id=$1`, runID).Scan(&total, &succ, &fail, &canc, &active); err != nil {
		return err
	}
	if active > 0 || total == 0 {
		return nil
	}
	final := "succeeded"
	switch {
	case status == "cancelling" || (canc > 0 && succ == 0 && fail == 0):
		final = "cancelled"
	case fail > 0 && succ > 0:
		final = "partial"
	case fail > 0 || canc > 0:
		final = "failed"
	}
	if status == final {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET status=$2, finished_at=now() WHERE id=$1`, runID, final); err != nil {
		return err
	}
	if final == "failed" || final == "partial" {
		if err := s.raiseAlert(ctx, tx, tenant, "warning", "run_failed", "run", runID, fmt.Sprintf("Run %s finished %s (%d/%d devices failed)", runID[:8], final, fail, total)); err != nil {
			return err
		}
	}
	s.publishEvent(tenant, "run.updated", runID, map[string]any{"status": final})
	return nil
}

// finishRunDevice applies the completion of a run.execute operation.
func (s *Server) finishRunDevice(ctx context.Context, tx pgx.Tx, o opRow, req contracts.CompleteRequest) ([]func(), error) {
	var p contracts.RunPayload
	_ = json.Unmarshal(o.Payload, &p)
	st := "succeeded"
	errMsg := ""
	if req.Status != "succeeded" {
		st = "failed"
		errMsg = trunc(req.ErrorCode+": "+req.ErrorMessage, 1000)
		if req.ErrorCode == "cancelled" {
			st = "cancelled"
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE run_devices SET status=$2, error=$3, finished_at=now() WHERE id=$1 AND status IN ('queued','running','waiting_approval')`, p.RunDeviceID, st, errMsg); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE device_leases SET released_at=now() WHERE id=$1 AND released_at IS NULL`, p.LeaseID); err != nil {
		return nil, err
	}
	s.metrics.runs.WithLabelValues(st).Inc()
	if err := s.aggregateRun(ctx, tx, p.RunID); err != nil {
		return nil, err
	}
	return []func(){func() { s.publishEvent(o.TenantID, "run.updated", p.RunID, map[string]any{"device_status": st}) }}, nil
}

// decideStep approves or rejects a human_approval step.
func (s *Server) decideStep(c *rc) error {
	runID, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	stepID, err := c.uuidParam("step_id")
	if err != nil {
		return err
	}
	decision := map[string]string{"approve": "approved", "reject": "rejected"}[c.param("decision")]
	if decision == "" {
		return errNotFound
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `UPDATE step_runs SET status=$4, decided_by=$5, decided_at=now() WHERE id=$1 AND run_id=$2 AND tenant_id=$3 AND status='waiting_approval'`,
			stepID, runID, c.tenantID, decision, c.user.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("not_waiting", "step is not waiting for approval")
		}
		if _, err := tx.Exec(c.ctx, `UPDATE run_devices SET status='running' WHERE id=(SELECT run_device_id FROM step_runs WHERE id=$1) AND status='waiting_approval'`, stepID); err != nil {
			return err
		}
		_ = c.audit(s, tx, "run.step."+decision, "step_run", stepID, map[string]any{"run_id": runID})
		s.publishEvent(c.tenantID, "run.updated", runID, map[string]any{"step": stepID, "decision": decision})
		return c.json(200, map[string]any{"step_id": stepID, "status": decision})
	})
}

// ---- schedules ----

func (s *Server) listSchedules(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT s.*, w.name AS workflow_name FROM schedules s JOIN workflows w ON w.id=s.workflow_id WHERE s.tenant_id=$1 ORDER BY s.name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) createSchedule(c *rc) error {
	var req struct {
		Name        string    `json:"name"`
		WorkflowID  string    `json:"workflow_id"`
		Cron        string    `json:"cron"`
		Timezone    string    `json:"timezone"`
		Target      RunTarget `json:"target"`
		Concurrency int       `json:"concurrency"`
		Enabled     *bool     `json:"enabled"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	if req.Timezone == "" {
		req.Timezone = "UTC"
	}
	next, err := nextFire(req.Cron, req.Timezone, time.Now())
	if err != nil {
		return badRequest("%v", err)
	}
	if req.Concurrency <= 0 {
		req.Concurrency = 1
	}
	if len(req.Target.DeviceIDs) == 0 && len(req.Target.Labels) == 0 {
		return badRequest("target.device_ids or target.labels required")
	}
	enabled := req.Enabled == nil || *req.Enabled
	tgt, _ := json.Marshal(req.Target)
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(c.ctx, `INSERT INTO schedules(tenant_id, workflow_id, name, cron, timezone, target, concurrency, enabled, next_run_at, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id::text`, c.tenantID, req.WorkflowID, req.Name, req.Cron, req.Timezone, tgt, req.Concurrency, enabled, next, c.user.ID).Scan(&id); err != nil {
			return err
		}
		_ = c.audit(s, tx, "schedule.create", "schedule", id, map[string]any{"cron": req.Cron})
		return c.json(201, map[string]any{"id": id, "next_run_at": next})
	})
}

func (s *Server) patchSchedule(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Enabled *bool   `json:"enabled"`
		Cron    *string `json:"cron"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var cron, tz string
		if err := tx.QueryRow(c.ctx, `SELECT cron, timezone FROM schedules WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, id, c.tenantID).Scan(&cron, &tz); err != nil {
			return errNotFound
		}
		if req.Cron != nil {
			cron = *req.Cron
		}
		next, err := nextFire(cron, tz, time.Now())
		if err != nil {
			return badRequest("%v", err)
		}
		if _, err := tx.Exec(c.ctx, `UPDATE schedules SET cron=$2, next_run_at=$3, enabled=coalesce($4, enabled) WHERE id=$1`, id, cron, next, req.Enabled); err != nil {
			return err
		}
		_ = c.audit(s, tx, "schedule.update", "schedule", id, map[string]any{"cron": cron, "enabled": req.Enabled})
		return c.json(200, map[string]any{"id": id, "next_run_at": next})
	})
}

func (s *Server) deleteSchedule(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `DELETE FROM schedules WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "schedule.delete", "schedule", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

var _ = strings.TrimSpace
