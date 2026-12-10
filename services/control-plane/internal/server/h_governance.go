package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/entitlement"
)

func (s *Server) listAlerts(c *rc) error {
	p, err := parsePage(c.r)
	if err != nil {
		return err
	}
	status := c.r.URL.Query().Get("status")
	return c.tx(s, func(tx pgx.Tx) error {
		q := `SELECT * FROM alerts WHERE tenant_id=$1`
		args := []any{c.tenantID}
		if status != "" {
			q += ` AND status=$2`
			args = append(args, status)
		}
		out, err := listJSON(c.ctx, tx, p, q, args...)
		if err != nil {
			return err
		}
		return c.json(200, out)
	})
}

func (s *Server) alertAction(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	act := c.param("action")
	return c.tx(s, func(tx pgx.Tx) error {
		var q string
		switch act {
		case "ack":
			q = `UPDATE alerts SET status='acknowledged', acknowledged_by=$3, acknowledged_at=now() WHERE id=$1 AND tenant_id=$2 AND status='open'`
		case "resolve":
			q = `UPDATE alerts SET status='resolved', resolved_at=now(), acknowledged_by=coalesce(acknowledged_by,$3) WHERE id=$1 AND tenant_id=$2 AND status<>'resolved'`
		default:
			return errNotFound
		}
		tag, err := tx.Exec(c.ctx, q, id, c.tenantID, c.user.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("invalid_state", "alert cannot be %sed in its current state", act)
		}
		_ = c.audit(s, tx, "alert."+act, "alert", id, nil)
		return c.json(200, map[string]any{"id": id, "action": act})
	})
}

func (s *Server) listAudit(c *rc) error {
	p, err := parsePage(c.r)
	if err != nil {
		return err
	}
	q := c.r.URL.Query()
	where := "tenant_id=$1"
	args := []any{c.tenantID}
	if a := q.Get("action"); a != "" {
		args = append(args, a+"%")
		where += " AND action LIKE $2"
	}
	if o := q.Get("outcome"); o != "" {
		args = append(args, o)
		where += fmt.Sprintf(" AND outcome=$%d", len(args))
	}
	return c.tx(s, func(tx pgx.Tx) error {
		out, err := listJSON(c.ctx, tx, p, `SELECT a.*, coalesce(u.email, a.actor_id) AS actor_label FROM audit_events a LEFT JOIN users u ON a.actor_type='user' AND u.id::text=a.actor_id WHERE a.`+where, args...)
		if err != nil {
			return err
		}
		return c.json(200, out)
	})
}

func (s *Server) usage(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		lim, err := s.limits(c.ctx, tx, c.tenantID)
		if err != nil {
			return err
		}
		recs, err := allJSON(c.ctx, tx, `SELECT metric, period_start, quantity FROM usage_records WHERE tenant_id=$1 AND period_start > current_date - 31 ORDER BY period_start, metric`, c.tenantID)
		if err != nil {
			return err
		}
		var devices, workers, active int
		_ = tx.QueryRow(c.ctx, `SELECT count(*) FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL`, c.tenantID).Scan(&devices)
		_ = tx.QueryRow(c.ctx, `SELECT count(*) FROM workers WHERE tenant_id=$1 AND status<>'revoked'`, c.tenantID).Scan(&workers)
		_ = tx.QueryRow(c.ctx, `SELECT count(*) FROM run_devices WHERE tenant_id=$1 AND status IN ('queued','running','waiting_approval')`, c.tenantID).Scan(&active)
		return c.json(200, map[string]any{"limits": lim, "current": map[string]int{"devices": devices, "workers": workers, "concurrent_runs": active},
			"records": recs, "billing": "No payment provider is integrated. Usage is metered for reporting only."})
	})
}

func (s *Server) getEntitlements(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		lim, err := s.limits(c.ctx, tx, c.tenantID)
		if err != nil {
			return err
		}
		js, err := allJSON(c.ctx, tx, `SELECT id, plan, key_id, valid_from, valid_until, revoked_at, created_at, payload FROM entitlements WHERE tenant_id=$1 ORDER BY created_at DESC`, c.tenantID)
		if err != nil {
			return err
		}
		keys := make([]string, 0, len(s.verifier.Keys))
		for k := range s.verifier.Keys {
			keys = append(keys, k)
		}
		return c.json(200, map[string]any{"effective": lim, "items": js, "trusted_key_ids": keys})
	})
}

func (s *Server) uploadEntitlement(c *rc) error {
	var req entitlement.Signed
	if err := decode(c.r, &req); err != nil {
		return err
	}
	p, err := s.verifier.Verify(req, c.tenantID, time.Now())
	if err != nil {
		return unprocessable("invalid_entitlement", err.Error(), nil)
	}
	raw, _ := base64.StdEncoding.DecodeString(req.Payload)
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(c.ctx, `INSERT INTO entitlements(tenant_id, plan, payload, payload_raw, signature, key_id, valid_from, valid_until)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id::text`, c.tenantID, p.Plan, json.RawMessage(raw), req.Payload, req.Signature, req.KeyID, p.ValidFrom, p.ValidUntil).Scan(&id); err != nil {
			return err
		}
		_ = c.audit(s, tx, "entitlement.upload", "entitlement", id, map[string]any{"plan": p.Plan, "max_devices": p.MaxDevices})
		return c.json(201, map[string]any{"id": id, "limits": entitlement.LimitsOf(p)})
	})
}

func (s *Server) metricsSummary(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT
			(SELECT coalesce(json_object_agg(state, n), '{}') FROM (SELECT state, count(*) n FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL GROUP BY state) x) AS devices_by_state,
			(SELECT count(*) FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL AND engine='mock') AS mock_devices,
			(SELECT count(*) FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL AND engine<>'mock') AS real_devices,
			(SELECT coalesce(json_object_agg(status, n), '{}') FROM (SELECT status, count(*) n FROM workers WHERE tenant_id=$1 GROUP BY status) x) AS workers_by_status,
			(SELECT coalesce(json_object_agg(status, n), '{}') FROM (SELECT status, count(*) n FROM runs WHERE tenant_id=$1 AND created_at > now()-interval '24 hours' GROUP BY status) x) AS runs_24h,
			(SELECT coalesce(json_object_agg(status, n), '{}') FROM (SELECT rd.status, count(*) n FROM run_devices rd JOIN runs r ON r.id=rd.run_id WHERE rd.tenant_id=$1 AND r.created_at > now()-interval '24 hours' GROUP BY rd.status) x) AS run_devices_24h,
			(SELECT count(*) FROM alerts WHERE tenant_id=$1 AND status='open') AS open_alerts,
			(SELECT json_build_object('samples', count(*), 'p50_s', percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at-created_at)),
				'p95_s', percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at-created_at)),
				'p99_s', percentile_cont(0.99) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at-created_at)))
				FROM operations WHERE tenant_id=$1 AND kind IN ('device.start','device.restart') AND status='succeeded' AND created_at > now()-interval '7 days') AS start_latency,
			(SELECT json_build_object('samples', count(*), 'failed', count(*) FILTER (WHERE status='failed'))
				FROM operations WHERE tenant_id=$1 AND created_at > now()-interval '24 hours' AND status IN ('succeeded','failed')) AS operations_24h`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}
