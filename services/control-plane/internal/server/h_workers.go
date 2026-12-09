package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
)

// workerCtx is the authenticated worker.
type workerCtx struct {
	ID, TenantID, CredID string
	CredExpires          time.Time
}

const credentialTTL = 30 * 24 * time.Hour

func (s *Server) workerAuth(r *http.Request) (workerCtx, error) {
	var w workerCtx
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Worker ")
	if !ok || !strings.HasPrefix(tok, "dfw_") {
		return w, errUnauthorized
	}
	var status string
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `UPDATE worker_credentials c SET last_used_at=now()
			FROM workers w WHERE c.secret_hash=$1 AND c.revoked_at IS NULL AND c.expires_at > now() AND w.id=c.worker_id
			RETURNING c.worker_id::text, c.tenant_id::text, c.id::text, c.expires_at, w.status`, auth.HashToken(tok)).Scan(&w.ID, &w.TenantID, &w.CredID, &w.CredExpires, &status)
	})
	if err != nil || status == "revoked" {
		return w, errf(401, "worker_unauthenticated", "worker credential invalid, expired or revoked")
	}
	return w, nil
}

func (s *Server) wroute(fn func(http.ResponseWriter, *http.Request, workerCtx) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		wc, err := s.workerAuth(r)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := fn(w, r, wc); err != nil {
			writeErr(w, r, err)
		}
	}
}

func (s *Server) workerRoutes(r chi.Router) {
	r.Post("/worker/enroll", s.enroll)
	r.Post("/worker/heartbeat", s.wroute(s.heartbeat))
	r.Post("/worker/operations/claim", s.wroute(s.claim))
	r.Post("/worker/operations/{id}/complete", s.wroute(s.complete))
	r.Post("/worker/operations/{id}/extend", s.wroute(s.extend))
	r.Post("/worker/steps", s.wroute(s.stepReport))
	r.Get("/worker/steps/{id}", s.wroute(s.stepStatus))
	r.Post("/worker/secrets/resolve", s.wroute(s.resolveSecret))
	r.Post("/worker/artifacts", s.wroute(s.workerUploadArtifact))
	r.Get("/worker/apps/{id}/download", s.wroute(s.workerDownloadApp))
	r.Post("/worker/integrations/call", s.wroute(s.workerIntegrationCall))
	r.Get("/worker/link", s.linkWS)
}

// ---- admin endpoints ----

func (s *Server) listWorkers(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT w.id, w.name, w.status, w.draining, w.hostname, w.os, w.arch, w.version, w.resources, w.labels,
			w.last_heartbeat_at, w.created_at,
			(SELECT count(*) FROM devices d WHERE d.worker_id=w.id AND d.deleted_at IS NULL) AS device_count,
			(SELECT coalesce(sum((d.requested_spec->>'ram_mb')::int),0) FROM devices d WHERE d.worker_id=w.id AND d.deleted_at IS NULL) AS allocated_ram_mb,
			(SELECT coalesce(json_agg(json_build_object('engine', c.engine, 'supported', c.supported, 'reasons', c.reasons, 'abis', c.abis, 'details', c.details) ORDER BY c.engine), '[]')
			   FROM worker_capabilities c WHERE c.worker_id=w.id) AS capabilities
			FROM workers w WHERE w.tenant_id=$1 ORDER BY w.name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) getWorker(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT w.*, (SELECT coalesce(json_agg(c), '[]') FROM worker_capabilities c WHERE c.worker_id=w.id) AS capabilities
			FROM workers w WHERE w.id=$1 AND w.tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

func (s *Server) createEnrollmentToken(c *rc) error {
	var req struct {
		Name       string `json:"name"`
		TTLMinutes int    `json:"ttl_minutes"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	if req.TTLMinutes <= 0 || req.TTLMinutes > 7*24*60 {
		req.TTLMinutes = 60
	}
	tok := auth.RandomToken("dfe_", 32)
	exp := time.Now().Add(time.Duration(req.TTLMinutes) * time.Minute)
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(c.ctx, `INSERT INTO enrollment_tokens(tenant_id,name,token_hash,expires_at,created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id::text`,
			c.tenantID, req.Name, auth.HashToken(tok), exp, c.user.ID).Scan(&id); err != nil {
			return err
		}
		_ = c.audit(s, tx, "worker.enrollment_token.create", "enrollment_token", id, map[string]any{"name": req.Name})
		return c.json(201, map[string]any{"id": id, "token": tok, "expires_at": exp, "note": "shown once; single use"})
	})
}

func (s *Server) drainWorker(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Draining bool `json:"draining"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `UPDATE workers SET draining=$3 WHERE id=$1 AND tenant_id=$2 AND status<>'revoked'`, id, c.tenantID, req.Draining)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "worker.drain", "worker", id, map[string]any{"draining": req.Draining})
		s.publishEvent(c.tenantID, "worker.updated", id, map[string]any{"draining": req.Draining})
		return c.json(200, map[string]any{"id": id, "draining": req.Draining})
	})
}

func (s *Server) revokeWorker(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `UPDATE workers SET status='revoked', draining=true WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		if _, err := tx.Exec(c.ctx, `UPDATE worker_credentials SET revoked_at=now() WHERE worker_id=$1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE operations SET status='cancelled', error_code='worker_revoked', finished_at=now() WHERE worker_id=$1 AND status IN ('queued')`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE devices SET state='unknown', last_error='worker revoked', state_changed_at=now() WHERE worker_id=$1 AND deleted_at IS NULL`, id); err != nil {
			return err
		}
		_ = c.audit(s, tx, "worker.revoke", "worker", id, nil)
		s.publishEvent(c.tenantID, "worker.updated", id, map[string]any{"status": "revoked"})
		return c.json(200, map[string]any{"id": id, "status": "revoked"})
	})
}

func (s *Server) capabilities(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT c.engine, bool_or(c.supported AND w.status='online') AS available,
			count(*) FILTER (WHERE c.supported AND w.status='online') AS online_workers,
			coalesce(json_agg(json_build_object('worker', w.name, 'status', w.status, 'supported', c.supported, 'reasons', c.reasons, 'details', c.details)), '[]') AS workers
			FROM worker_capabilities c JOIN workers w ON w.id=c.worker_id WHERE c.tenant_id=$1 AND w.status<>'revoked' GROUP BY c.engine ORDER BY c.engine`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js, "features": map[string]any{
			"webrtc": false, "screenshot_stream": true, "image_selectors": false,
			"note": "WebRTC streaming and image-template selectors are not implemented; screenshot (JPEG) streaming is used.",
		}})
	})
}

// ---- worker protocol ----

func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	var req contracts.EnrollRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, r, err)
		return
	}
	if err := validName(req.Name); err != nil {
		writeErr(w, r, err)
		return
	}
	var resp contracts.EnrollResponse
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		var tokID string
		err := tx.QueryRow(r.Context(), `UPDATE enrollment_tokens SET used_at=now() WHERE token_hash=$1 AND used_at IS NULL AND expires_at > now()
			RETURNING id::text, tenant_id::text`, auth.HashToken(req.Token)).Scan(&tokID, &resp.TenantID)
		if err != nil {
			return errf(401, "invalid_enrollment_token", "enrollment token invalid, expired or already used")
		}
		lim, err := s.limits(r.Context(), tx, resp.TenantID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM workers WHERE tenant_id=$1 AND status<>'revoked'`, resp.TenantID).Scan(&n); err != nil {
			return err
		}
		if n >= lim.MaxWorkers {
			return errf(403, "quota_exceeded", "worker quota reached (%d) for plan %s", lim.MaxWorkers, lim.Plan)
		}
		labels, _ := json.Marshal(req.Labels)
		if req.Labels == nil {
			labels = []byte("{}")
		}
		if err := tx.QueryRow(r.Context(), `INSERT INTO workers(tenant_id,name,hostname,os,arch,version,labels,status) VALUES ($1,$2,$3,$4,$5,$6,$7,'offline')
			RETURNING id::text`, resp.TenantID, req.Name, trunc(req.Hostname, 255), trunc(req.OS, 32), trunc(req.Arch, 32), trunc(req.Version, 32), labels).Scan(&resp.WorkerID); err != nil {
			return err
		}
		resp.Credential = auth.RandomToken("dfw_", 32)
		resp.ExpiresAt = time.Now().Add(credentialTTL)
		if _, err := tx.Exec(r.Context(), `INSERT INTO worker_credentials(tenant_id, worker_id, secret_hash, expires_at) VALUES ($1,$2,$3,$4)`,
			resp.TenantID, resp.WorkerID, auth.HashToken(resp.Credential), resp.ExpiresAt); err != nil {
			return err
		}
		return s.audit(r.Context(), tx, resp.TenantID, "worker", resp.WorkerID, "worker.enroll", "worker", resp.WorkerID, "success", requestID(r.Context()), map[string]any{"name": req.Name})
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, 201, resp)
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	var req contracts.HeartbeatRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	var draining, wasOffline bool
	var events []func()
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		res, _ := json.Marshal(req.Resources)
		var prev string
		if err := tx.QueryRow(ctx, `SELECT status FROM workers WHERE id=$1 FOR UPDATE`, wc.ID).Scan(&prev); err != nil {
			return err
		}
		if prev == "revoked" {
			return errf(401, "worker_unauthenticated", "worker revoked")
		}
		wasOffline = prev != "online"
		if err := tx.QueryRow(ctx, `UPDATE workers SET status='online', last_heartbeat_at=now(), resources=$2, hostname=$3, os=$4, arch=$5, version=$6
			WHERE id=$1 RETURNING draining`, wc.ID, res, trunc(req.Hostname, 255), trunc(req.OS, 32), trunc(req.Arch, 32), trunc(req.Version, 32)).Scan(&draining); err != nil {
			return err
		}
		for _, cp := range req.Capabilities {
			reasons, _ := json.Marshal(cp.Reasons)
			details, _ := json.Marshal(cp)
			if cp.Reasons == nil {
				reasons = []byte("[]")
			}
			abis := cp.ABIs
			if abis == nil {
				abis = []string{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO worker_capabilities(tenant_id, worker_id, engine, supported, reasons, abis, details, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,now()) ON CONFLICT (worker_id, engine) DO UPDATE SET supported=EXCLUDED.supported, reasons=EXCLUDED.reasons,
				abis=EXCLUDED.abis, details=EXCLUDED.details, updated_at=now()`, wc.TenantID, wc.ID, trunc(cp.Engine, 32), cp.Supported, reasons, abis, details); err != nil {
				return err
			}
		}
		if wasOffline {
			if _, err := tx.Exec(ctx, `UPDATE alerts SET status='resolved', resolved_at=now() WHERE tenant_id=$1 AND dedupe_key=$2 AND status<>'resolved'`,
				wc.TenantID, "worker_offline:"+wc.ID); err != nil {
				return err
			}
		}
		evs, err := s.reconcileInventory(ctx, tx, wc, req.Inventory)
		events = evs
		return err
	})
	if err != nil {
		return err
	}
	if wasOffline {
		s.publishEvent(wc.TenantID, "worker.updated", wc.ID, map[string]any{"status": "online"})
	}
	for _, f := range events {
		f()
	}
	return writeOK(w, contracts.HeartbeatResponse{Draining: draining, ServerTime: time.Now().UTC(), HeartbeatInterval: 5, CredentialExpires: wc.CredExpires})
}

func writeOK(w http.ResponseWriter, v any) error { writeJSON(w, 200, v); return nil }

// reconcileInventory aligns observed device state with what the worker reports. Devices with in-flight
// operations are skipped to avoid flapping; missing devices are flagged, never silently marked stopped.
func (s *Server) reconcileInventory(ctx context.Context, tx pgx.Tx, wc workerCtx, inv []contracts.InventoryItem) ([]func(), error) {
	seen := map[string]contracts.InventoryItem{}
	for _, it := range inv {
		seen[it.DeviceID] = it
	}
	rows, err := tx.Query(ctx, `SELECT d.id::text, d.state FROM devices d WHERE d.worker_id=$1 AND d.deleted_at IS NULL
		AND d.state NOT IN ('pending','provisioning','deleting')
		AND NOT EXISTS (SELECT 1 FROM operations o WHERE o.device_id=d.id AND o.status IN ('queued','running') AND o.kind LIKE 'device.%')`, wc.ID)
	if err != nil {
		return nil, err
	}
	type dv struct{ id, state string }
	var devs []dv
	for rows.Next() {
		var d dv
		if err := rows.Scan(&d.id, &d.state); err != nil {
			rows.Close()
			return nil, err
		}
		devs = append(devs, d)
	}
	rows.Close()
	var evs []func()
	for _, d := range devs {
		it, ok := seen[d.id]
		switch {
		case ok && it.Observed.State != d.state && validObservedState(it.Observed.State):
			ev, err := s.setDeviceState(ctx, tx, wc.TenantID, d.id, it.Observed.State, it.Observed.Message, &it.Observed)
			if err != nil {
				return nil, err
			}
			evs = append(evs, ev)
		case !ok && d.state != adapters.StateError:
			ev, err := s.setDeviceState(ctx, tx, wc.TenantID, d.id, adapters.StateError, "device missing from worker inventory", nil)
			if err != nil {
				return nil, err
			}
			evs = append(evs, ev)
		}
	}
	return evs, nil
}

func validObservedState(s string) bool {
	switch s {
	case adapters.StateStopped, adapters.StateRunning, adapters.StateStarting, adapters.StateStopping, adapters.StateError:
		return true
	}
	return false
}

func (s *Server) claim(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	if wait < 0 || wait > 25 {
		wait = 20
	}
	// Consume the (empty) body so net/http starts its background read and cancels
	// r.Context() promptly when the worker disconnects during the long poll.
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
	ch, _ := s.waiter(wc.ID)
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		op, err := s.claimOp(r.Context(), wc)
		if err != nil {
			return err
		}
		if op != nil {
			return writeOK(w, map[string]any{"operation": op})
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		poll := time.Second
		if remaining < poll {
			poll = remaining
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-ch:
		case <-time.After(poll):
		}
	}
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		return errNotFound
	}
	var req contracts.CompleteRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := s.completeOp(r.Context(), wc, id, req); err != nil {
		return err
	}
	return writeOK(w, map[string]any{"ok": true})
}

// extend renews the operation lease while long work (workflow runs) is in progress.
func (s *Server) extend(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		return errNotFound
	}
	var req struct {
		FencingToken int64 `json:"fencing_token"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var exp time.Time
	var cancel bool
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		err := tx.QueryRow(r.Context(), `UPDATE operations SET lease_expires_at=now()+make_interval(secs => $4), updated_at=now()
			WHERE id=$1 AND worker_id=$2 AND fencing_token=$3 AND status='running' RETURNING lease_expires_at`,
			id, wc.ID, req.FencingToken, s.cfg.OperationLease.Seconds()).Scan(&exp)
		if err != nil {
			return conflict("stale_fencing_token", "lease no longer held")
		}
		_, err = tx.Exec(r.Context(), `UPDATE device_leases l SET expires_at=$2 FROM run_devices rd WHERE rd.operation_id=$1 AND l.id=rd.lease_id AND l.released_at IS NULL`, id, exp.Add(30*time.Second))
		if err != nil {
			return err
		}
		return tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM run_devices rd JOIN runs ru ON ru.id=rd.run_id WHERE rd.operation_id=$1 AND ru.status IN ('cancelling','cancelled'))`, id).Scan(&cancel)
	})
	if err != nil {
		return err
	}
	return writeOK(w, map[string]any{"lease_expires_at": exp, "cancel": cancel})
}
