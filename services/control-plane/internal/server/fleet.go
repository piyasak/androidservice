package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
	"github.com/piyasak/androidservice/services/control-plane/internal/entitlement"
)

// limits returns the verified entitlement limits for a tenant (community defaults otherwise).
func (s *Server) limits(ctx context.Context, tx pgx.Tx, tenantID string) (entitlement.Limits, error) {
	rows, err := tx.Query(ctx, `SELECT key_id, payload_raw, signature FROM entitlements WHERE tenant_id=$1 AND revoked_at IS NULL
		AND valid_from <= now() AND valid_until > now() ORDER BY created_at DESC LIMIT 5`, tenantID)
	if err != nil {
		return entitlement.Limits{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var sgn entitlement.Signed
		if err := rows.Scan(&sgn.KeyID, &sgn.Payload, &sgn.Signature); err != nil {
			return entitlement.Limits{}, err
		}
		if p, err := s.verifier.Verify(sgn, tenantID, time.Now()); err == nil {
			return entitlement.LimitsOf(p), nil
		}
	}
	return entitlement.Community, rows.Err()
}

const deviceCols = `d.id, d.name, d.engine, d.state, d.desired_state, d.worker_id, w.name AS worker_name, w.status AS worker_status,
	d.profile_id, p.name AS profile_name, d.image_id, i.name AS image_name, d.requested_spec, d.observed_spec, d.conditions, d.labels,
	d.last_error, d.quarantined, d.restart_count, d.secrets_used, d.state_changed_at, d.created_at, d.updated_at,
	d.from_snapshot_id, (d.engine = 'mock') AS is_mock`

const deviceFrom = ` FROM devices d LEFT JOIN workers w ON w.id=d.worker_id JOIN device_profiles p ON p.id=d.profile_id JOIN android_images i ON i.id=d.image_id `

func (s *Server) listDevices(c *rc) error {
	p, err := parsePage(c.r)
	if err != nil {
		return err
	}
	q := c.r.URL.Query()
	where := []string{"d.tenant_id=$1", "d.deleted_at IS NULL"}
	args := []any{c.tenantID}
	if st := q.Get("state"); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("d.state=$%d", len(args)))
	}
	if wk := q.Get("worker_id"); wk != "" {
		if !isUUID(wk) {
			return badRequest("invalid worker_id")
		}
		args = append(args, wk)
		where = append(where, fmt.Sprintf("d.worker_id=$%d", len(args)))
	}
	if lbl := q.Get("label"); lbl != "" {
		k, v, ok := strings.Cut(lbl, "=")
		if !ok {
			return badRequest("label filter must be key=value")
		}
		b, _ := json.Marshal(map[string]string{k: v})
		args = append(args, b)
		where = append(where, fmt.Sprintf("d.labels @> $%d::jsonb", len(args)))
	}
	if search := q.Get("q"); search != "" {
		args = append(args, "%"+strings.ReplaceAll(search, "%", `\%`)+"%")
		where = append(where, fmt.Sprintf("d.name ILIKE $%d", len(args)))
	}
	return c.tx(s, func(tx pgx.Tx) error {
		out, err := listJSON(c.ctx, tx, p, "SELECT "+deviceCols+deviceFrom+" WHERE "+strings.Join(where, " AND "), args...)
		if err != nil {
			return err
		}
		return c.json(200, out)
	})
}

func (s *Server) getDevice(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, "SELECT "+deviceCols+`,
			(SELECT coalesce(json_agg(json_build_object('id',o.id,'kind',o.kind,'status',o.status,'error_code',o.error_code,'error_message',o.error_message,'created_at',o.created_at,'finished_at',o.finished_at) ORDER BY o.created_at DESC), '[]')
			   FROM (SELECT * FROM operations WHERE device_id=d.id ORDER BY created_at DESC LIMIT 20) o) AS recent_operations,
			(SELECT row_to_json(l) FROM (SELECT holder_kind, holder_id, expires_at FROM device_leases WHERE device_id=d.id AND released_at IS NULL) l) AS lease`+
			deviceFrom+" WHERE d.id=$1 AND d.tenant_id=$2", id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

type placementWorker struct {
	ID, Name  string
	Resources contracts.Resources
	Caps      adapters.Capabilities
	AllocMB   int
	Reasons   []string
	FreeMB    int
}

// place chooses a worker by measured capacity (PRD §3 capacity admission). Caller holds row locks.
func (s *Server) place(ctx context.Context, tx pgx.Tx, tenantID, engine string, spec adapters.Spec, preferWorker string) (string, []map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT w.id::text, w.name, w.resources, c.details,
			(SELECT coalesce(sum((d.requested_spec->>'ram_mb')::int),0) FROM devices d WHERE d.worker_id=w.id AND d.deleted_at IS NULL)
		FROM workers w JOIN worker_capabilities c ON c.worker_id=w.id AND c.engine=$2
		WHERE w.tenant_id=$1 AND w.status='online' AND NOT w.draining ORDER BY w.id FOR UPDATE OF w`, tenantID, engine)
	if err != nil {
		return "", nil, err
	}
	var cands []placementWorker
	for rows.Next() {
		var p placementWorker
		var res, caps []byte
		if err := rows.Scan(&p.ID, &p.Name, &res, &caps, &p.AllocMB); err != nil {
			rows.Close()
			return "", nil, err
		}
		_ = json.Unmarshal(res, &p.Resources)
		_ = json.Unmarshal(caps, &p.Caps)
		cands = append(cands, p)
	}
	rows.Close()
	var rejections []map[string]any
	var ok []placementWorker
	for _, p := range cands {
		if preferWorker != "" && p.ID != preferWorker {
			continue
		}
		p.Reasons = spec.Validate(p.Caps)
		p.FreeMB = p.Resources.SchedulableMemMB - p.AllocMB
		if p.FreeMB < spec.RAMMB {
			p.Reasons = append(p.Reasons, fmt.Sprintf("insufficient schedulable memory: %d MiB free after reserve, %d MiB requested", p.FreeMB, spec.RAMMB))
		}
		if !p.Resources.Simulated && p.Resources.DiskFreeMB-spec.DiskGB*1024 < 2048 {
			p.Reasons = append(p.Reasons, fmt.Sprintf("insufficient disk: %d MiB free, %d GiB requested plus 2 GiB headroom", p.Resources.DiskFreeMB, spec.DiskGB))
		}
		if len(p.Reasons) > 0 {
			rejections = append(rejections, map[string]any{"worker": p.Name, "reasons": p.Reasons})
			continue
		}
		ok = append(ok, p)
	}
	if len(ok) == 0 {
		if len(cands) == 0 {
			rejections = append(rejections, map[string]any{"worker": "*", "reasons": []string{"no online, non-draining worker supports engine " + engine}})
		}
		return "", rejections, nil
	}
	// Spread: most free memory first.
	sort.Slice(ok, func(i, j int) bool { return ok[i].FreeMB > ok[j].FreeMB })
	return ok[0].ID, nil, nil
}

type createDeviceReq struct {
	Name      string            `json:"name"`
	ProfileID string            `json:"profile_id"`
	ImageID   string            `json:"image_id"`
	Labels    map[string]string `json:"labels"`
	Start     bool              `json:"start"`
	WorkerID  string            `json:"worker_id,omitempty"`
}

func specFrom(ctx context.Context, tx pgx.Tx, tenantID, profileID, imageID string) (adapters.Spec, string, bool, error) {
	var spec adapters.Spec
	var engine, imgABI string
	var approved bool
	// The image decides the Android version: the device runs whatever the image contains.
	err := tx.QueryRow(ctx, `SELECT p.cpu_cores, p.ram_mb, p.disk_gb, p.width, p.height, p.dpi, p.abi, p.hardware, i.android_version, i.source_ref, i.engine, i.abi, i.approved
		FROM device_profiles p, android_images i WHERE p.id=$1 AND i.id=$2 AND p.tenant_id=$3 AND i.tenant_id=$3`,
		profileID, imageID, tenantID).Scan(&spec.CPUCores, &spec.RAMMB, &spec.DiskGB, &spec.Width, &spec.Height, &spec.DPI, &spec.ABI, &spec.Hardware, &spec.AndroidVersion, &spec.ImageRef, &engine, &imgABI, &approved)
	if err != nil {
		return spec, "", false, badRequest("profile or image not found")
	}
	if imgABI != spec.ABI {
		return spec, "", false, unprocessable("unsupported_profile", "profile ABI does not match image ABI", []string{fmt.Sprintf("profile abi %s, image abi %s", spec.ABI, imgABI)})
	}
	return spec, engine, approved, nil
}

func validLabels(l map[string]string) error {
	if len(l) > 20 {
		return badRequest("at most 20 labels")
	}
	for k, v := range l {
		if len(k) == 0 || len(k) > 63 || len(v) > 128 {
			return badRequest("label keys 1..63 chars, values up to 128")
		}
	}
	return nil
}

func (s *Server) createDevice(c *rc) error {
	var req createDeviceReq
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	if (req.ProfileID != "" && !isUUID(req.ProfileID)) || !isUUID(req.ImageID) {
		return badRequest("image_id required; profile_id, if given, must be an id")
	}
	if err := validLabels(req.Labels); err != nil {
		return err
	}
	var out json.RawMessage
	var devID, opID string
	err := c.tx(s, func(tx pgx.Tx) error {
		if req.ProfileID == "" {
			// No template named: the tenant's default.
			id, err := defaultProfileID(c, tx)
			if err != nil {
				return err
			}
			if id == "" {
				return badRequest("profile_id required: no default hardware template is set")
			}
			req.ProfileID = id
		}
		spec, engine, approved, err := specFrom(c.ctx, tx, c.tenantID, req.ProfileID, req.ImageID)
		if err != nil {
			return err
		}
		if !approved {
			return unprocessable("image_not_approved", "image must be approved (license reviewed) before use", nil)
		}
		spec.Labels = req.Labels
		lim, err := s.limits(c.ctx, tx, c.tenantID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(c.ctx, `SELECT count(*) FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL`, c.tenantID).Scan(&n); err != nil {
			return err
		}
		if n >= lim.MaxDevices {
			return errf(403, "quota_exceeded", "device quota reached (%d) for plan %s", lim.MaxDevices, lim.Plan)
		}
		if req.WorkerID != "" && !isUUID(req.WorkerID) {
			return badRequest("invalid worker_id")
		}
		workerID, rejections, err := s.place(c.ctx, tx, c.tenantID, engine, spec, req.WorkerID)
		if err != nil {
			return err
		}
		if workerID == "" {
			return unprocessable("unsupported_or_no_capacity", "no worker can host this device", rejections)
		}
		devID = uuid.NewString()
		specJSON, _ := json.Marshal(spec)
		labels, _ := json.Marshal(req.Labels)
		if req.Labels == nil {
			labels = []byte("{}")
		}
		desired := "stopped"
		if req.Start {
			desired = "running"
		}
		if _, err := tx.Exec(c.ctx, `INSERT INTO devices(id, tenant_id, name, worker_id, profile_id, image_id, engine, state, desired_state, requested_spec, labels)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'provisioning',$8,$9,$10)`, devID, c.tenantID, req.Name, workerID, req.ProfileID, req.ImageID, engine, desired, specJSON, labels); err != nil {
			return err
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpDeviceCreate, WorkerID: workerID, DeviceID: devID,
			Payload: contracts.DevicePayload{Spec: spec}, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		if err := c.audit(s, tx, "device.create", "device", devID, map[string]any{"name": req.Name, "engine": engine}); err != nil {
			return err
		}
		out, err = oneJSON(c.ctx, tx, "SELECT "+deviceCols+deviceFrom+" WHERE d.id=$1", devID)
		return err
	})
	if err != nil {
		return err
	}
	s.publishEvent(c.tenantID, "device.updated", devID, map[string]any{"state": "provisioning"})
	return c.json(202, map[string]any{"device": out, "operation_id": opID})
}

func (s *Server) patchDevice(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Name   *string            `json:"name"`
		Labels *map[string]string `json:"labels"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		if req.Name != nil {
			if err := validName(*req.Name); err != nil {
				return err
			}
			if _, err := tx.Exec(c.ctx, `UPDATE devices SET name=$3, updated_at=now() WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL`, id, c.tenantID, *req.Name); err != nil {
				return err
			}
		}
		if req.Labels != nil {
			if err := validLabels(*req.Labels); err != nil {
				return err
			}
			b, _ := json.Marshal(*req.Labels)
			if _, err := tx.Exec(c.ctx, `UPDATE devices SET labels=$3, updated_at=now() WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL`, id, c.tenantID, b); err != nil {
				return err
			}
		}
		js, err := oneJSON(c.ctx, tx, "SELECT "+deviceCols+deviceFrom+" WHERE d.id=$1 AND d.tenant_id=$2 AND d.deleted_at IS NULL", id, c.tenantID)
		if err != nil {
			return err
		}
		_ = c.audit(s, tx, "device.update", "device", id, nil)
		return c.json(200, js)
	})
}

type devRow struct {
	ID, Name, State, Desired, Engine, WorkerID, WorkerStatus string
	Quarantined                                              bool
}

func loadDevice(ctx context.Context, tx pgx.Tx, tenantID, id string) (devRow, error) {
	var d devRow
	err := tx.QueryRow(ctx, `SELECT d.id::text, d.name, d.state, d.desired_state, d.engine, coalesce(d.worker_id::text,''), coalesce(w.status,'offline'), d.quarantined
		FROM devices d LEFT JOIN workers w ON w.id=d.worker_id WHERE d.id=$1 AND d.tenant_id=$2 AND d.deleted_at IS NULL FOR UPDATE OF d`, id, tenantID).
		Scan(&d.ID, &d.Name, &d.State, &d.Desired, &d.Engine, &d.WorkerID, &d.WorkerStatus, &d.Quarantined)
	if err != nil {
		return d, errNotFound
	}
	return d, nil
}

func inflight(ctx context.Context, tx pgx.Tx, deviceID string, kinds ...string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM operations WHERE device_id=$1 AND status IN ('queued','running') AND kind = ANY($2) ORDER BY created_at DESC LIMIT 1`, deviceID, kinds).Scan(&id)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	return id, err
}

func (s *Server) deviceAction(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	var resp map[string]any
	status := 202
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if req.Action == "clear_quarantine" {
			if _, err := tx.Exec(c.ctx, `UPDATE devices SET quarantined=false, restart_count=0, restart_window_start=NULL WHERE id=$1`, id); err != nil {
				return err
			}
			_, _ = tx.Exec(c.ctx, `UPDATE alerts SET status='resolved', resolved_at=now() WHERE tenant_id=$1 AND dedupe_key=$2 AND status<>'resolved'`, c.tenantID, "device_quarantined:"+id)
			status = 200
			resp = map[string]any{"device_id": id, "quarantined": false}
			return c.audit(s, tx, "device.clear_quarantine", "device", id, nil)
		}
		if req.Action == "reset" {
			return s.resetDevice(c, tx, d, &resp)
		}
		var kind, desired, trans string
		switch req.Action {
		case "start":
			kind, desired, trans = contracts.OpDeviceStart, "running", adapters.StateStarting
		case "stop":
			kind, desired, trans = contracts.OpDeviceStop, "stopped", adapters.StateStopping
		case "restart":
			kind, desired, trans = contracts.OpDeviceRestart, "running", adapters.StateStarting
		default:
			return badRequest("action must be start, stop, restart, reset or clear_quarantine")
		}
		if d.Quarantined && req.Action != "stop" {
			return conflict("quarantined", "device is quarantined after repeated failures; clear quarantine first")
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		// Idempotency: an identical in-flight operation is returned instead of enqueuing a duplicate.
		if prev, err := inflight(c.ctx, tx, id, kind); err != nil {
			return err
		} else if prev != "" {
			resp = map[string]any{"operation_id": prev, "deduplicated": true}
			return nil
		}
		if (req.Action == "start" && d.State == adapters.StateRunning) || (req.Action == "stop" && d.State == adapters.StateStopped) {
			if _, err := tx.Exec(c.ctx, `UPDATE devices SET desired_state=$2 WHERE id=$1`, id, desired); err != nil {
				return err
			}
			status = 200
			resp = map[string]any{"operation_id": nil, "state": d.State, "note": "already in requested state"}
			return nil
		}
		if d.State == adapters.StateProvisioning || d.State == adapters.StateDeleting {
			return conflict("invalid_state", "device is %s", d.State)
		}
		opID, err := s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: kind, WorkerID: d.WorkerID, DeviceID: id, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE devices SET desired_state=$2, state=$3, state_changed_at=now(), updated_at=now() WHERE id=$1`, id, desired, trans); err != nil {
			return err
		}
		resp = map[string]any{"operation_id": opID}
		return c.audit(s, tx, "device."+req.Action, "device", id, nil)
	})
	if err != nil {
		return err
	}
	s.publishEvent(c.tenantID, "device.updated", id, resp)
	return c.json(status, resp)
}

// deleteDevice is destructive: the caller must confirm by repeating the device name.
func (s *Server) deleteDevice(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	confirm := c.r.URL.Query().Get("confirm")
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if confirm != d.Name {
			return errf(400, "confirmation_required", "repeat the device name in ?confirm= to delete it")
		}
		if prev, err := inflight(c.ctx, tx, id, contracts.OpDeviceDelete); err != nil {
			return err
		} else if prev != "" {
			opID = prev
			return nil
		}
		var busy bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM device_leases WHERE device_id=$1 AND released_at IS NULL)`, id).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return conflict("device_leased", "device is leased by a running workflow; cancel the run first")
		}
		if d.WorkerID == "" || d.WorkerStatus == "revoked" {
			// No worker can act: mark deleted directly (nothing to clean up remotely).
			_, err := s.setDeviceState(c.ctx, tx, c.tenantID, id, adapters.StateDeleted, "deleted without worker", nil)
			return err
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline; retry when it reconnects")
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpDeviceDelete, WorkerID: d.WorkerID, DeviceID: id, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE devices SET desired_state='deleted', state='deleting', state_changed_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		return c.audit(s, tx, "device.delete", "device", id, map[string]any{"name": d.Name})
	})
	if err != nil {
		return err
	}
	s.publishEvent(c.tenantID, "device.updated", id, map[string]any{"state": "deleting"})
	return c.json(202, map[string]any{"operation_id": opID})
}

// ---- apps on devices ----

func (s *Server) listDeviceApps(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT a.id AS app_id, a.package_name, a.version_name, a.sha256, da.status, da.error, da.updated_at
			FROM device_apps da JOIN apps a ON a.id=da.app_id WHERE da.device_id=$1 AND da.tenant_id=$2 ORDER BY a.package_name`, id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) installApp(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		AppID string `json:"app_id"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if !isUUID(req.AppID) {
		return badRequest("app_id required")
	}
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		var p contracts.AppPayload
		var approved, builtin bool
		if err := tx.QueryRow(c.ctx, `SELECT id::text, package_name, sha256, approved, builtin FROM apps WHERE id=$1 AND tenant_id=$2`, req.AppID, c.tenantID).
			Scan(&p.AppID, &p.PackageName, &p.SHA256, &approved, &builtin); err != nil {
			return errNotFound
		}
		if !approved {
			return unprocessable("app_not_approved", "only approved apps (reviewed SHA-256) can be installed", nil)
		}
		if builtin && d.Engine != adapters.EngineMock {
			return unprocessable("unsupported_operation", "the built-in synthetic app only exists for the mock engine", nil)
		}
		p.DownloadURL = "/api/v1/worker/apps/" + p.AppID + "/download"
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpAppInstall, WorkerID: d.WorkerID, DeviceID: id, Payload: p, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `INSERT INTO device_apps(tenant_id, device_id, app_id, status) VALUES ($1,$2,$3,'installing')
			ON CONFLICT (device_id, app_id) DO UPDATE SET status='installing', error='', updated_at=now()`, c.tenantID, id, p.AppID); err != nil {
			return err
		}
		return c.audit(s, tx, "device.app.install", "device", id, map[string]any{"package": p.PackageName, "sha256": p.SHA256})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"operation_id": opID})
}

func (s *Server) appAction(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	appID, err := c.uuidParam("app_id")
	if err != nil {
		return err
	}
	kind := map[string]string{"launch": contracts.OpAppLaunch, "stop": contracts.OpAppStop}[c.param("action")]
	if kind == "" {
		return errNotFound
	}
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		var p contracts.AppPayload
		if err := tx.QueryRow(c.ctx, `SELECT a.id::text, a.package_name, a.sha256 FROM apps a JOIN device_apps da ON da.app_id=a.id
			WHERE a.id=$1 AND da.device_id=$2 AND a.tenant_id=$3 AND da.status='installed' AND a.approved`, appID, id, c.tenantID).Scan(&p.AppID, &p.PackageName, &p.SHA256); err != nil {
			return unprocessable("app_not_installed", "app is not installed (or not approved) on this device", nil)
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: kind, WorkerID: d.WorkerID, DeviceID: id, Payload: p, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		return c.audit(s, tx, "device.app."+c.param("action"), "device", id, map[string]any{"package": p.PackageName})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"operation_id": opID})
}

// setDeviceConditions changes a running device's network, battery, location or rotation. The fields left out
// keep their current value; the conditions end when the device stops.
func (s *Server) setDeviceConditions(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var in adapters.Conditions
	if err := decode(c.r, &in); err != nil {
		return err
	}
	if errs := in.Validate(); len(errs) > 0 {
		return unprocessable("invalid_conditions", "conditions rejected", errs)
	}
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		if d.State != adapters.StateRunning {
			return conflict("device_not_running", "conditions can only be set on a running device")
		}
		caps, err := s.capability(c.ctx, tx, d.WorkerID, d.Engine)
		if err != nil {
			return err
		}
		if u := in.Unsupported(caps); len(u) > 0 {
			return unprocessable("condition_unsupported", "this engine cannot set: "+strings.Join(u, ", "), u)
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpSetConditions, WorkerID: d.WorkerID, DeviceID: id,
			Payload: contracts.ConditionsPayload{Conditions: in}, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		return c.audit(s, tx, "device.conditions", "device", id, map[string]any{"set": in.Dimensions()})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"operation_id": opID})
}

// ---- snapshots and clones (F11) ----

func (s *Server) listSnapshots(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT s.*, d.name AS device_name FROM snapshots s LEFT JOIN devices d ON d.id=s.device_id WHERE s.tenant_id=$1 ORDER BY s.created_at DESC`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) capability(ctx context.Context, tx pgx.Tx, workerID, engine string) (adapters.Capabilities, error) {
	var b []byte
	var cp adapters.Capabilities
	if err := tx.QueryRow(ctx, `SELECT details FROM worker_capabilities WHERE worker_id=$1 AND engine=$2`, workerID, engine).Scan(&b); err != nil {
		return cp, err
	}
	err := json.Unmarshal(b, &cp)
	return cp, err
}

func (s *Server) snapshotDevice(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	var opID, snapID string
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		cp, err := s.capability(c.ctx, tx, d.WorkerID, d.Engine)
		if err != nil || !cp.Snapshot {
			return unprocessable("unsupported_operation", "snapshots are not supported by engine "+d.Engine+" on this worker", nil)
		}
		var secretsUsed bool
		if err := tx.QueryRow(c.ctx, `SELECT secrets_used FROM devices WHERE id=$1`, id).Scan(&secretsUsed); err != nil {
			return err
		}
		if secretsUsed {
			return unprocessable("not_clean_template", "device has used secrets; only clean templates may be snapshotted (no copied credentials)", nil)
		}
		if d.State != adapters.StateStopped {
			return conflict("invalid_state", "stop the device before taking a snapshot")
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		snapID = uuid.NewString()
		if _, err := tx.Exec(c.ctx, `INSERT INTO snapshots(id, tenant_id, device_id, worker_id, name, engine) VALUES ($1,$2,$3,$4,$5,$6)`, snapID, c.tenantID, id, d.WorkerID, req.Name, d.Engine); err != nil {
			return err
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpSnapshot, WorkerID: d.WorkerID, DeviceID: id,
			Payload: map[string]string{"snapshot_id": snapID}, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		return c.audit(s, tx, "device.snapshot", "device", id, map[string]any{"snapshot": req.Name})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"operation_id": opID, "snapshot_id": snapID})
}

// resetDevice returns a device cloned from a template to that template's state (everything since is
// discarded). It runs the same restore operation as a clone, on the worker that holds the template.
func (s *Server) resetDevice(c *rc, tx pgx.Tx, d devRow, resp *map[string]any) error {
	if !auth.Can(c.role, auth.PermDeviceManage) {
		return forbidden("reset discards the device's data and needs device.manage")
	}
	var snapID, snapWorker, snapStatus string
	var spec []byte
	if err := tx.QueryRow(c.ctx, `SELECT coalesce(d.from_snapshot_id::text,''), coalesce(s.worker_id::text,''), coalesce(s.status,''), d.requested_spec
		FROM devices d LEFT JOIN snapshots s ON s.id=d.from_snapshot_id WHERE d.id=$1`, d.ID).Scan(&snapID, &snapWorker, &snapStatus, &spec); err != nil {
		return err
	}
	if snapID == "" {
		return conflict("no_template", "only devices created from a snapshot can be reset")
	}
	if snapStatus != "ready" {
		return conflict("snapshot_not_ready", "the device's snapshot is %s", snapStatus)
	}
	if snapWorker != d.WorkerID {
		return conflict("snapshot_elsewhere", "the device's snapshot is on another worker")
	}
	if d.WorkerStatus != "online" {
		return conflict("worker_offline", "the device's worker is offline")
	}
	if d.State == adapters.StateProvisioning || d.State == adapters.StateDeleting {
		return conflict("invalid_state", "device is %s", d.State)
	}
	if prev, err := inflight(c.ctx, tx, d.ID, contracts.OpRestore); err != nil {
		return err
	} else if prev != "" {
		*resp = map[string]any{"operation_id": prev, "deduplicated": true}
		return nil
	}
	var sp adapters.Spec
	_ = json.Unmarshal(spec, &sp)
	opID, err := s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpRestore, WorkerID: d.WorkerID, DeviceID: d.ID,
		Payload: contracts.DevicePayload{Spec: sp, SnapshotID: snapID}, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(c.ctx, `UPDATE devices SET desired_state='stopped', state='provisioning', state_changed_at=now(), updated_at=now() WHERE id=$1`, d.ID); err != nil {
		return err
	}
	*resp = map[string]any{"operation_id": opID}
	return c.audit(s, tx, "device.reset", "device", d.ID, map[string]any{"snapshot_id": snapID})
}

func (s *Server) cloneDevice(c *rc) error {
	var req struct {
		SnapshotID string            `json:"snapshot_id"`
		Name       string            `json:"name"`
		Labels     map[string]string `json:"labels"`
		// FreshStart: the clone discards whatever was done on it at every start (see adapters.Spec).
		FreshStart bool `json:"fresh_start"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	if !isUUID(req.SnapshotID) {
		return badRequest("snapshot_id required")
	}
	var devID, opID string
	err := c.tx(s, func(tx pgx.Tx) error {
		var workerID, srcDev, status string
		if err := tx.QueryRow(c.ctx, `SELECT coalesce(worker_id::text,''), coalesce(device_id::text,''), status FROM snapshots WHERE id=$1 AND tenant_id=$2`, req.SnapshotID, c.tenantID).
			Scan(&workerID, &srcDev, &status); err != nil {
			return errNotFound
		}
		if status != "ready" {
			return conflict("snapshot_not_ready", "snapshot is %s", status)
		}
		var profileID, imageID, engine string
		var spec []byte
		if err := tx.QueryRow(c.ctx, `SELECT profile_id::text, image_id::text, engine, requested_spec FROM devices WHERE id=$1`, srcDev).Scan(&profileID, &imageID, &engine, &spec); err != nil {
			return unprocessable("source_missing", "the snapshot's source device record is gone", nil)
		}
		var sp adapters.Spec
		_ = json.Unmarshal(spec, &sp)
		if req.FreshStart && engine != adapters.EngineAVD && engine != adapters.EngineMock {
			return unprocessable("fresh_start_unsupported", "engine "+engine+" cannot start devices fresh", nil)
		}
		// The clone's own choice, not the source device's.
		sp.FreshStart = req.FreshStart
		spec, err := json.Marshal(sp)
		if err != nil {
			return err
		}
		lim, err := s.limits(c.ctx, tx, c.tenantID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(c.ctx, `SELECT count(*) FROM devices WHERE tenant_id=$1 AND deleted_at IS NULL`, c.tenantID).Scan(&n); err != nil {
			return err
		}
		if n >= lim.MaxDevices {
			return errf(403, "quota_exceeded", "device quota reached (%d)", lim.MaxDevices)
		}
		// Snapshots are local to the worker that holds them.
		w, rej, err := s.place(c.ctx, tx, c.tenantID, engine, sp, workerID)
		if err != nil {
			return err
		}
		if w == "" {
			return unprocessable("unsupported_or_no_capacity", "snapshot's worker cannot host the clone", rej)
		}
		devID = uuid.NewString()
		labels, _ := json.Marshal(req.Labels)
		if req.Labels == nil {
			labels = []byte("{}")
		}
		if _, err := tx.Exec(c.ctx, `INSERT INTO devices(id, tenant_id, name, worker_id, profile_id, image_id, engine, state, requested_spec, labels, from_snapshot_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'provisioning',$8,$9,$10)`, devID, c.tenantID, req.Name, w, profileID, imageID, engine, spec, labels, req.SnapshotID); err != nil {
			return err
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpRestore, WorkerID: w, DeviceID: devID,
			Payload: contracts.DevicePayload{Spec: sp, SnapshotID: req.SnapshotID}, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		return c.audit(s, tx, "device.clone", "device", devID, map[string]any{"snapshot_id": req.SnapshotID, "fresh_start": req.FreshStart})
	})
	if err != nil {
		return err
	}
	return c.json(202, map[string]any{"device_id": devID, "operation_id": opID})
}

// ---- operations ----

func (s *Server) listOperations(c *rc) error {
	p, err := parsePage(c.r)
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		out, err := listJSON(c.ctx, tx, p, `SELECT id, kind, status, device_id, worker_id, attempts, max_attempts, error_code, error_message, correlation_id, created_at, finished_at
			FROM operations WHERE tenant_id=$1`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, out)
	})
}

func (s *Server) getOperation(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT id, kind, status, device_id, worker_id, attempts, max_attempts, error_code, error_message, result, correlation_id, created_at, claimed_at, finished_at
			FROM operations WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

// ---- live sessions (F04) ----

func (s *Server) createSession(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if req.Mode != "view" && req.Mode != "control" {
		return badRequest("mode must be view or control")
	}
	if req.Mode == "control" && !auth.Can(c.role, auth.PermDeviceControl) {
		return forbidden("role " + c.role + " may only view")
	}
	var ticket, sid string
	var exp time.Time
	err = c.tx(s, func(tx pgx.Tx) error {
		d, err := loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if d.State != adapters.StateRunning {
			return conflict("device_not_running", "device must be running to open a live session")
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "the device's worker is offline")
		}
		sid = uuid.NewString()
		exp = time.Now().Add(2 * time.Minute)
		ticket = auth.SignTicket(s.cfg.TicketSecret, auth.Ticket{Purpose: "stream", TenantID: c.tenantID, UserID: c.user.ID, DeviceID: id,
			WorkerID: d.WorkerID, Session: sid, Scope: req.Mode, Exp: exp.Unix()})
		return c.audit(s, tx, "device.session."+req.Mode, "device", id, map[string]any{"session": sid})
	})
	if err != nil {
		return err
	}
	return c.json(201, map[string]any{"session_id": sid, "ticket": ticket, "mode": req.Mode, "expires_at": exp,
		"ws_path": "/api/v1/stream?ticket=" + ticket, "transport": "jpeg-websocket", "webrtc": false})
}

func (s *Server) eventsTicket(c *rc) error {
	exp := time.Now().Add(time.Minute)
	t := auth.SignTicket(s.cfg.TicketSecret, auth.Ticket{Purpose: "events", TenantID: c.tenantID, UserID: c.user.ID, Exp: exp.Unix()})
	return c.json(201, map[string]any{"ticket": t, "expires_at": exp})
}

var _ = base64.StdEncoding
