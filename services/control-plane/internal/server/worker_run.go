package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
	"github.com/piyasak/androidservice/services/control-plane/internal/artifacts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
)

// runOp verifies that opID is a running run.execute operation claimed by this worker with this fencing token.
func (s *Server) runOp(ctx context.Context, tx pgx.Tx, wc workerCtx, opID string, token int64) (opRow, contracts.RunPayload, error) {
	var p contracts.RunPayload
	if !isUUID(opID) {
		return opRow{}, p, errNotFound
	}
	o, err := loadOpForUpdate(ctx, tx, opID)
	if err != nil || o.WorkerID != wc.ID || o.TenantID != wc.TenantID {
		return o, p, errNotFound
	}
	if o.Kind != contracts.OpRunExecute || o.Status != "running" || o.Fencing != token {
		return o, p, conflict("stale_fencing_token", "operation lease is no longer held by this claim")
	}
	err = json.Unmarshal(o.Payload, &p)
	return o, p, err
}

func (s *Server) stepReport(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	var req contracts.StepReport
	if err := decode(r, &req); err != nil {
		return err
	}
	switch req.Status {
	case "running", "succeeded", "failed", "skipped", "waiting_approval", "cancelled":
	default:
		return badRequest("invalid step status")
	}
	var resp contracts.StepReportResponse
	var runID string
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		o, p, err := s.runOp(ctx, tx, wc, req.OperationID, req.FencingToken)
		if err != nil {
			return err
		}
		if req.RunDeviceID != p.RunDeviceID || req.Seq < 0 || req.Seq > workflow.MaxStepBudget+10 || req.Attempt < 1 || req.Attempt > workflow.MaxRetryAttempts {
			return badRequest("step report does not match the claimed run")
		}
		runID = p.RunID
		out, _ := json.Marshal(boundOutput(req.Output))
		var art any
		if isUUID(req.ArtifactID) {
			art = req.ArtifactID
		}
		var finished any
		if req.Status != "running" && req.Status != "waiting_approval" {
			finished = time.Now()
		}
		// Duplicate reports (retransmissions) update the same row: (run_device, seq, attempt) is unique.
		err = tx.QueryRow(ctx, `INSERT INTO step_runs(tenant_id, run_id, run_device_id, node_id, node_type, seq, attempt, status, output, error, artifact_id, finished_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
			ON CONFLICT (run_device_id, seq, attempt) DO UPDATE SET status=CASE WHEN step_runs.status IN ('approved','rejected') THEN step_runs.status ELSE EXCLUDED.status END,
				output=EXCLUDED.output, error=EXCLUDED.error, artifact_id=coalesce(EXCLUDED.artifact_id, step_runs.artifact_id), finished_at=EXCLUDED.finished_at
			RETURNING id::text`, o.TenantID, p.RunID, p.RunDeviceID, trunc(req.NodeID, 64), trunc(req.NodeType, 32), req.Seq, req.Attempt, req.Status, out, trunc(req.Error, 2000), art, finished).Scan(&resp.StepID)
		if err != nil {
			return err
		}
		s.metrics.steps.WithLabelValues(req.NodeType, req.Status).Inc()
		if req.Status == "waiting_approval" {
			if _, err := tx.Exec(ctx, `UPDATE run_devices SET status='waiting_approval' WHERE id=$1 AND status='running'`, p.RunDeviceID); err != nil {
				return err
			}
			if err := s.raiseAlert(ctx, tx, o.TenantID, "info", "approval_required", "run", p.RunID, "A workflow step is waiting for human approval"); err != nil {
				return err
			}
		}
		if (req.NodeType == "device_start" || req.NodeType == "device_stop") && req.Status == "succeeded" && o.DeviceID != nil {
			st := "running"
			if req.NodeType == "device_stop" {
				st = "stopped"
			}
			if _, err := s.setDeviceState(ctx, tx, o.TenantID, *o.DeviceID, st, "", nil); err != nil {
				return err
			}
		}
		var runStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM runs WHERE id=$1`, p.RunID).Scan(&runStatus); err != nil {
			return err
		}
		resp.Cancel = runStatus == "cancelling" || runStatus == "cancelled"
		return nil
	})
	if err != nil {
		return err
	}
	s.publishEvent(wc.TenantID, "run.updated", runID, map[string]any{"step": req.NodeID, "status": req.Status})
	return writeOK(w, resp)
}

// boundOutput truncates untrusted screen-derived strings in step output.
func boundOutput(m map[string]any) map[string]any {
	out := map[string]any{}
	n := 0
	for k, v := range m {
		if n >= 20 {
			break
		}
		n++
		if s, ok := v.(string); ok {
			out[trunc(k, 64)] = trunc(s, 500)
		} else {
			out[trunc(k, 64)] = v
		}
	}
	return out
}

func (s *Server) stepStatus(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		return errNotFound
	}
	var status, runStatus string
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT sr.status, ru.status FROM step_runs sr JOIN run_devices rd ON rd.id=sr.run_device_id JOIN operations o ON o.id=rd.operation_id
			JOIN runs ru ON ru.id=sr.run_id WHERE sr.id=$1 AND o.worker_id=$2 AND sr.tenant_id=$3`, id, wc.ID, wc.TenantID).Scan(&status, &runStatus)
	})
	if err != nil {
		return errNotFound
	}
	d := "pending"
	if status == "approved" || status == "rejected" {
		d = status
	}
	return writeOK(w, contracts.StepReportResponse{StepID: id, Decision: d, Cancel: runStatus == "cancelling" || runStatus == "cancelled"})
}

// resolveSecret releases a secret value just-in-time to the worker executing a run whose immutable graph
// references it. Values are never stored in operation payloads or logs.
func (s *Server) resolveSecret(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	var req struct {
		OperationID  string `json:"operation_id"`
		FencingToken int64  `json:"fencing_token"`
		Name         string `json:"name"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var value []byte
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		o, p, err := s.runOp(ctx, tx, wc, req.OperationID, req.FencingToken)
		if err != nil {
			return err
		}
		g, err := workflow.Parse(p.Graph)
		if err != nil {
			return err
		}
		referenced := false
		for _, n := range g.Nodes {
			if n.Type == "type_secret" && n.Params["secret"] == req.Name {
				referenced = true
			}
		}
		if !referenced {
			_ = s.audit(ctx, tx, o.TenantID, "worker", wc.ID, "secret.resolve", "secret", req.Name, "denied", requestID(ctx), map[string]any{"reason": "not referenced by workflow"})
			return forbidden("secret is not referenced by this workflow version")
		}
		var ct, nonce []byte
		if err := tx.QueryRow(ctx, `SELECT ciphertext, nonce FROM secret_refs WHERE tenant_id=$1 AND name=$2`, o.TenantID, req.Name).Scan(&ct, &nonce); err != nil {
			return errNotFound
		}
		value, err = s.box.Open(o.TenantID, req.Name, ct, nonce)
		if err != nil {
			return fmt.Errorf("decrypt secret: %w", err)
		}
		if o.DeviceID != nil {
			// The device has now seen credentials: it is no longer a clean snapshot template.
			if _, err := tx.Exec(ctx, `UPDATE devices SET secrets_used=true WHERE id=$1`, *o.DeviceID); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, o.TenantID, "worker", wc.ID, "secret.resolve", "secret", req.Name, "success", requestID(ctx), map[string]any{"run_id": p.RunID})
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return writeOK(w, map[string]any{"value": string(value)})
}

func (s *Server) workerUploadArtifact(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	q := r.URL.Query()
	opID, kind := q.Get("operation_id"), q.Get("kind")
	token, _ := strconv.ParseInt(q.Get("fencing_token"), 10, 64)
	if kind != "screenshot" && kind != "log" && kind != "report" {
		return badRequest("kind must be screenshot, log or report")
	}
	ct := r.Header.Get("Content-Type")
	if kind == "screenshot" && ct != "image/jpeg" && ct != "image/png" {
		return badRequest("screenshots must be image/jpeg or image/png")
	}
	var tenant, runID string
	var dev *string
	var retention int
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		o, p, err := s.runOp(r.Context(), tx, wc, opID, token)
		if err != nil {
			return err
		}
		tenant, runID, dev = o.TenantID, p.RunID, o.DeviceID
		retention = s.tenantSettings(r.Context(), tx, tenant).ArtifactRetentionDays
		return nil
	})
	if err != nil {
		return err
	}
	id := uuid.NewString()
	size, sha, err := s.store.Put(artifacts.Key(tenant, id), http.MaxBytesReader(w, r.Body, 10<<20), 10<<20)
	if err != nil {
		return badRequest("artifact upload failed: %v", err)
	}
	err = s.db.System(r.Context(), func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `INSERT INTO artifacts(id, tenant_id, kind, content_type, size_bytes, sha256, storage_key, run_id, device_id, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9, now()+make_interval(days => $10))`, id, tenant, kind, ct, size, sha, artifacts.Key(tenant, id), runID, dev, retention)
		return err
	})
	if err != nil {
		_ = s.store.Delete(artifacts.Key(tenant, id))
		return err
	}
	writeJSON(w, 201, map[string]any{"id": id, "sha256": sha, "size_bytes": size})
	return nil
}

func (s *Server) workerDownloadApp(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		return errNotFound
	}
	var key, sha string
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		// Only approved apps of the worker's own tenant, and only while an install for it is in flight.
		return tx.QueryRow(r.Context(), `SELECT ar.storage_key, a.sha256 FROM apps a JOIN artifacts ar ON ar.id=a.artifact_id
			WHERE a.id=$1 AND a.tenant_id=$2 AND a.approved AND EXISTS (SELECT 1 FROM operations o WHERE o.worker_id=$3 AND o.kind='app.install'
			AND o.status='running' AND o.payload->>'app_id'=$1::text)`, id, wc.TenantID, wc.ID).Scan(&key, &sha)
	})
	if err != nil {
		return errNotFound
	}
	f, err := s.store.Open(key)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("X-Content-SHA256", sha)
	_, err = io.Copy(w, f)
	return err
}

func (s *Server) workerIntegrationCall(w http.ResponseWriter, r *http.Request, wc workerCtx) error {
	var req struct {
		OperationID  string `json:"operation_id"`
		FencingToken int64  `json:"fencing_token"`
		Integration  string `json:"integration"`
		Method       string `json:"method"`
		Path         string `json:"path"`
		Body         string `json:"body"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Method != "GET" && req.Method != "POST" && req.Method != "PUT" {
		return badRequest("method not allowed")
	}
	if !strings.HasPrefix(req.Path, "/") || strings.Contains(req.Path, "..") || strings.Contains(req.Path, "://") || strings.ContainsAny(req.Path, " \r\n\\@") {
		return badRequest("path must be a relative path beginning with /")
	}
	var base string
	var allowPrivate bool
	var tenant string
	err := s.db.System(r.Context(), func(tx pgx.Tx) error {
		o, p, err := s.runOp(r.Context(), tx, wc, req.OperationID, req.FencingToken)
		if err != nil {
			return err
		}
		tenant = o.TenantID
		g, err := workflow.Parse(p.Graph)
		if err != nil {
			return err
		}
		ok := false
		for _, n := range g.Nodes {
			if n.Type == "http_request" && n.Params["integration"] == req.Integration && n.Params["method"] == req.Method {
				ok = true
			}
		}
		if !ok {
			return forbidden("integration call not declared by this workflow version")
		}
		return tx.QueryRow(r.Context(), `SELECT base_url, allow_private FROM http_integrations WHERE tenant_id=$1 AND name=$2`, o.TenantID, req.Integration).Scan(&base, &allowPrivate)
	})
	if err != nil {
		return err
	}
	u, err := url.Parse(base + req.Path)
	if err != nil {
		return badRequest("invalid url")
	}
	ctx := context.WithValue(r.Context(), allowPrivateKey{}, allowPrivate)
	hreq, err := http.NewRequestWithContext(ctx, req.Method, u.String(), bytes.NewReader([]byte(req.Body)))
	if err != nil {
		return badRequest("invalid request")
	}
	if req.Body != "" {
		hreq.Header.Set("Content-Type", "application/json")
	}
	hreq.Header.Set("User-Agent", "DroidFleet-Integration/1")
	resp, err := s.http.Do(hreq)
	outcome := "success"
	result := map[string]any{}
	if err != nil {
		outcome = "failure"
		result["error"] = trunc(err.Error(), 300)
	} else {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		result["status"] = resp.StatusCode
		result["body"] = string(b) // untrusted
	}
	_ = s.db.System(r.Context(), func(tx pgx.Tx) error {
		return s.audit(r.Context(), tx, tenant, "worker", wc.ID, "integration.call", "integration", req.Integration, outcome, requestID(r.Context()),
			map[string]any{"method": req.Method, "path": trunc(req.Path, 200), "status": result["status"]})
	})
	return writeOK(w, result)
}

// ---- artifacts for users ----

func (s *Server) artifactURL(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM artifacts WHERE id=$1 AND tenant_id=$2 AND kind<>'apk')`, id, c.tenantID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errNotFound
		}
		exp := time.Now().Add(5 * time.Minute).Unix()
		sig := auth.SignURL(s.cfg.ArtifactSecret, c.tenantID, id, exp)
		return c.json(200, map[string]any{"url": fmt.Sprintf("/api/v1/artifacts/%s/content?t=%s&exp=%d&sig=%s", id, c.tenantID, exp, sig), "expires_at": time.Unix(exp, 0).UTC()})
	})
}

func (s *Server) artifactContent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	q := r.URL.Query()
	tenant := q.Get("t")
	exp, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
	if !isUUID(id) || !isUUID(tenant) || !auth.CheckURL(s.cfg.ArtifactSecret, tenant, id, exp, q.Get("sig")) {
		writeErr(w, r, forbidden("invalid or expired artifact URL"))
		return
	}
	var key, ct string
	err := s.db.Tenant(r.Context(), tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT storage_key, content_type FROM artifacts WHERE id=$1 AND tenant_id=$2`, id, tenant).Scan(&key, &ct)
	})
	if err != nil {
		writeErr(w, r, errNotFound)
		return
	}
	f, err := s.store.Open(key)
	if err != nil {
		writeErr(w, r, errNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Disposition", "inline")
	_, _ = io.Copy(w, f)
}
