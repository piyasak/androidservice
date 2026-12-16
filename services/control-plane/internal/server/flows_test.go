package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/services/control-plane/internal/entitlement"
)

const (
	admin     = "admin@demo.local"
	operator  = "operator@demo.local"
	viewer    = "viewer@demo.local"
	auditor   = "auditor@demo.local"
	acmeOwner = "owner@acme.local"
)

func (e *env) workerOnline(user string, n int) {
	e.t.Helper()
	eventually(e.t, 5*time.Second, "workers online", func() bool {
		_, out := e.call(user, "GET", "/api/v1/workers", nil)
		c := 0
		for _, w := range items(out) {
			if w["status"] == "online" {
				c++
			}
		}
		return c >= n
	})
}

func (e *env) seededWorkflow(user string) string {
	for _, w := range items(e.req(200, user, "GET", "/api/v1/workflows", nil)) {
		if w["name"] == "Synthetic login and add items" {
			return w["id"].(string)
		}
	}
	e.t.Fatal("seeded workflow missing")
	return ""
}

func (e *env) waitRun(user, id string, want ...string) map[string]any {
	e.t.Helper()
	var run map[string]any
	eventually(e.t, 20*time.Second, "run "+id+" to reach "+strings.Join(want, "|"), func() bool {
		_, run = e.call(user, "GET", "/api/v1/runs/"+id, nil)
		for _, w := range want {
			if run["status"] == w {
				return true
			}
		}
		return false
	})
	return run
}

// installSynthetic installs the built-in synthetic app through the API and waits for it.
func (e *env) installSynthetic(user, device string) {
	e.t.Helper()
	var app string
	for _, a := range items(e.req(200, user, "GET", "/api/v1/apps", nil)) {
		if a["package_name"] == "com.droidfleet.synthetic" {
			app = a["id"].(string)
		}
	}
	if app == "" {
		e.t.Fatal("synthetic app missing from catalog")
	}
	e.req(202, user, "POST", "/api/v1/devices/"+device+"/apps", map[string]any{"app_id": app})
	eventually(e.t, 10*time.Second, "synthetic app installed", func() bool {
		for _, a := range items(e.req(200, user, "GET", "/api/v1/devices/"+device+"/apps", nil)) {
			if a["package_name"] == "com.droidfleet.synthetic" && a["status"] == "installed" {
				return true
			}
		}
		return false
	})
}

func TestSyntheticWorkflowRunAndArtifacts(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-run", nil)
	e.workerOnline(admin, 1)
	d1 := e.createDevice(admin, "run-a", true, map[string]string{"pool": "qa"})
	d2 := e.createDevice(admin, "run-b", true, map[string]string{"pool": "qa"})
	e.waitState(admin, d1, "running")
	e.waitState(admin, d2, "running")
	e.installSynthetic(operator, d1)
	e.installSynthetic(operator, d2)
	wf := e.seededWorkflow(operator)
	runID := e.req(202, operator, "POST", "/api/v1/runs", map[string]any{"workflow_id": wf, "target": map[string]any{"labels": map[string]string{"pool": "qa"}},
		"concurrency": 2, "inputs": map[string]any{"username": "alice"}})["run_id"].(string)
	run := e.waitRun(operator, runID, "succeeded", "failed")
	if run["status"] != "succeeded" {
		b, _ := json.MarshalIndent(run["devices"], "", " ")
		t.Fatalf("run failed: %s", b)
	}
	// The seeded secret value is "syn-<random>"; it must never appear in run records.
	if b, _ := json.Marshal(run); strings.Contains(string(b), `"syn-`) {
		t.Fatal("secret value leaked into run/step records")
	}
	devs := run["devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("expected 2 run devices, got %d", len(devs))
	}
	var artifact string
	for _, d := range devs {
		dm := d.(map[string]any)
		if dm["is_mock"] != true {
			t.Fatal("mock device not flagged is_mock")
		}
		steps := dm["steps"].([]any)
		if len(steps) < 15 {
			t.Fatalf("expected the full synthetic flow, got %d steps", len(steps))
		}
		for _, s := range steps {
			sm := s.(map[string]any)
			if a, ok := sm["artifact_id"].(string); ok && a != "" {
				artifact = a
			}
		}
	}
	if artifact == "" {
		t.Fatal("no screenshot artifact recorded")
	}
	u := e.req(200, operator, "POST", "/api/v1/artifacts/"+artifact+"/url", nil)["url"].(string)
	resp, err := http.Get(e.ts.URL + u)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") || len(body) < 100 {
		t.Fatalf("artifact fetch: %d %s (%d bytes)", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}
	// Tampered signature and foreign tenant are refused.
	if r2, _ := http.Get(e.ts.URL + strings.Replace(u, "sig=", "sig=00", 1)); r2.StatusCode != 403 && r2.StatusCode != 401 {
		t.Fatalf("tampered artifact URL: %d", r2.StatusCode)
	}
	e.req(404, acmeOwner, "POST", "/api/v1/artifacts/"+artifact+"/url", nil)
	e.req(404, acmeOwner, "GET", "/api/v1/runs/"+runID, nil)
	// Secret resolution was audited, and the device is marked as having used secrets.
	_, aud := e.call(auditor, "GET", "/api/v1/audit?action=secret.resolve", nil)
	if len(items(aud)) == 0 {
		t.Fatalf("expected secret.resolve audit events, got %v", aud)
	}
	// Leases released after the run.
	var leases int
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM device_leases WHERE released_at IS NULL`).Scan(&leases)
	})
	if leases != 0 {
		t.Fatalf("expected leases released, %d active", leases)
	}
}

func TestRunCancel(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-cancel", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "cancel-a", true, nil)
	e.waitState(admin, d, "running")
	graph := map[string]any{"schema_version": 1, "nodes": []any{
		map[string]any{"id": "start", "type": "trigger_manual"},
		map[string]any{"id": "wait", "type": "delay", "params": map[string]any{"ms": 60000}},
		map[string]any{"id": "done", "type": "report", "params": map[string]any{"message": "never"}},
	}, "edges": []any{map[string]any{"from": "start", "to": "wait"}, map[string]any{"from": "wait", "to": "done"}}}
	wf := e.req(201, admin, "POST", "/api/v1/workflows", map[string]any{"name": "slow", "graph": graph})
	if iss, _ := wf["issues"].([]any); len(iss) > 0 {
		t.Fatalf("graph issues: %v", iss)
	}
	id := wf["id"].(string)
	e.req(200, admin, "POST", "/api/v1/workflows/"+id+"/versions/1/publish", nil)
	runID := e.req(202, operator, "POST", "/api/v1/runs", map[string]any{"workflow_id": id, "target": map[string]any{"device_ids": []string{d}}})["run_id"].(string)
	e.waitRun(operator, runID, "running")
	e.req(403, viewer, "POST", "/api/v1/runs/"+runID+"/cancel", nil)
	e.req(202, operator, "POST", "/api/v1/runs/"+runID+"/cancel", nil)
	run := e.waitRun(operator, runID, "cancelled")
	for _, rd := range run["devices"].([]any) {
		if st := rd.(map[string]any)["status"]; st != "cancelled" {
			t.Fatalf("run device status %v", st)
		}
	}
}

func TestRBACAndTenantIsolation(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-rbac", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "rbac-a", true, nil)
	e.waitState(admin, d, "running")

	// Viewer: read-only.
	e.req(200, viewer, "GET", "/api/v1/devices/"+d, nil)
	p, i := e.catalog(admin)
	e.req(403, viewer, "POST", "/api/v1/devices", map[string]any{"name": "nope", "profile_id": p, "image_id": i})
	e.req(403, viewer, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "stop"})
	e.req(403, viewer, "POST", "/api/v1/devices/"+d+"/sessions", map[string]any{"mode": "control"})
	e.req(201, viewer, "POST", "/api/v1/devices/"+d+"/sessions", map[string]any{"mode": "view"})
	e.req(403, viewer, "GET", "/api/v1/audit", nil)
	e.req(403, operator, "POST", "/api/v1/secrets", map[string]any{"name": "x", "value": "y"})
	e.req(403, operator, "POST", "/api/v1/users", map[string]any{"email": "x@demo.local", "role": "viewer"})
	e.req(200, auditor, "GET", "/api/v1/audit", nil)
	e.req(403, auditor, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "stop"})
	// Denials are audited.
	_, aud := e.call(auditor, "GET", "/api/v1/audit?outcome=denied", nil)
	if len(items(aud)) == 0 {
		t.Fatal("expected denied audit events")
	}
	// Secrets are write-only.
	sec := e.req(200, admin, "GET", "/api/v1/secrets", nil)
	if b, _ := json.Marshal(sec); strings.Contains(string(b), "synthetic-pass") || strings.Contains(string(b), "ciphertext") {
		t.Fatalf("secret material exposed: %s", b)
	}

	// Another tenant cannot see or touch demo resources.
	e.req(404, acmeOwner, "GET", "/api/v1/devices/"+d, nil)
	e.req(404, acmeOwner, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "stop"})
	e.req(404, acmeOwner, "POST", "/api/v1/devices/"+d+"/sessions", map[string]any{"mode": "view"})
	if n := len(items(e.req(200, acmeOwner, "GET", "/api/v1/devices", nil))); n != 0 {
		t.Fatalf("acme sees %d devices", n)
	}
	// Selecting a tenant you are not a member of is refused.
	var demoTenant string
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT id::text FROM tenants WHERE slug='demo'`).Scan(&demoTenant)
	})
	if code, _ := e.call(acmeOwner, "GET", "/api/v1/devices", nil, "X-Tenant-ID", demoTenant); code != 403 && code != 404 {
		t.Fatalf("foreign X-Tenant-ID: expected 403/404, got %d", code)
	}
	// RLS second layer: a tenant transaction with no Go-side filter still sees only its rows.
	var acmeTenant string
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT id::text FROM tenants WHERE slug='acme-demo'`).Scan(&acmeTenant)
	})
	var visible int
	if err := e.db.Tenant(context.Background(), acmeTenant, func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM devices`).Scan(&visible)
	}); err != nil {
		t.Fatal(err)
	}
	if visible != 0 {
		t.Fatalf("RLS leak: acme transaction sees %d devices", visible)
	}
	var none int
	_ = e.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM devices`).Scan(&none)
	if none != 0 {
		t.Fatalf("RLS leak: no-tenant connection sees %d devices", none)
	}
	// Unauthenticated access.
	if code, _ := e.call("", "GET", "/api/v1/devices", nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
}

func TestIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-idem", nil)
	e.workerOnline(admin, 1)
	p, i := e.catalog(admin)
	body := map[string]any{"name": "idem-a", "profile_id": p, "image_id": i}
	a := e.req(202, admin, "POST", "/api/v1/devices", body, "Idempotency-Key", "key-123")
	b := e.req(202, admin, "POST", "/api/v1/devices", body, "Idempotency-Key", "key-123")
	if a["device"].(map[string]any)["id"] != b["device"].(map[string]any)["id"] {
		t.Fatal("replay created a different device")
	}
	body["name"] = "idem-b"
	e.req(422, admin, "POST", "/api/v1/devices", body, "Idempotency-Key", "key-123")
	if n := len(items(e.req(200, admin, "GET", "/api/v1/devices", nil))); n != 1 {
		t.Fatalf("expected 1 device, got %d", n)
	}
	// Duplicate names are a conflict, not a second device.
	body["name"] = "idem-a"
	e.req(409, admin, "POST", "/api/v1/devices", body)
}

func TestHeartbeatLossMarksUnknownAndStopsScheduling(t *testing.T) {
	e := newEnv(t)
	stop, wid := e.startWorker(admin, "w-hb", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "hb-a", true, nil)
	e.waitState(admin, d, "running")
	stop()
	eventually(t, 10*time.Second, "worker offline", func() bool {
		_, w := e.call(admin, "GET", "/api/v1/workers/"+wid, nil)
		return w["status"] == "offline"
	})
	e.waitState(admin, d, "unknown")
	// No placement on an offline worker; device actions refuse cleanly.
	e.createDeviceExpect(admin, "hb-b", false, nil, 422)
	e.req(409, operator, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "stop"})
	_, al := e.call(admin, "GET", "/api/v1/alerts", nil)
	found := false
	for _, a := range items(al) {
		if a["kind"] == "worker_offline" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected worker_offline alert, got %v", al)
	}
}

func TestRecoveryQuarantine(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-q", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "flaky", true, map[string]string{"mock.fail_start": "always"})
	eventually(t, 20*time.Second, "device quarantined", func() bool {
		_, dev := e.call(admin, "GET", "/api/v1/devices/"+d, nil)
		return dev["quarantined"] == true
	})
	e.req(409, operator, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "start"})
	_, al := e.call(admin, "GET", "/api/v1/alerts", nil)
	found := false
	for _, a := range items(al) {
		if a["kind"] == "device_quarantined" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected device_quarantined alert")
	}
}

func TestEntitlementQuota(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-quota", nil)
	e.workerOnline(admin, 1)
	for n := 0; n < 10; n++ {
		e.createDevice(admin, fmt.Sprintf("q-%02d", n), false, nil)
	}
	out := e.createDeviceExpect(admin, "q-10", false, nil, 403)
	if out["error"].(map[string]any)["code"] != "quota_exceeded" {
		t.Fatalf("unexpected error %v", out)
	}
	var demoTenant string
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT id::text FROM tenants WHERE slug='demo'`).Scan(&demoTenant)
	})
	now := time.Now().UTC()
	p := entitlement.Payload{TenantID: demoTenant, Plan: "team", MaxDevices: 12, MaxConcurrentRuns: 4, MaxWorkers: 4, ValidFrom: now.Add(-time.Hour), ValidUntil: now.Add(24 * time.Hour), Issuer: "test"}
	signed, _ := entitlement.Sign("test", e.priv, p)
	// Bound to tenant: acme cannot use demo's entitlement.
	e.req(422, acmeOwner, "POST", "/api/v1/entitlements", signed)
	// Tampered payload rejected.
	bad := signed
	bad.Signature = signed.Signature[:10] + "AAAA" + signed.Signature[14:]
	e.req(422, "owner@demo.local", "POST", "/api/v1/entitlements", bad)
	e.req(403, admin, "POST", "/api/v1/entitlements", signed) // admin lacks billing.manage
	e.req(201, "owner@demo.local", "POST", "/api/v1/entitlements", signed)
	e.createDevice(admin, "q-10", false, nil)
}

func TestStreamingViewAndControl(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-stream", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "stream-a", true, nil)
	e.waitState(admin, d, "running")
	wsURL := "ws" + strings.TrimPrefix(e.ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// View-only: frames arrive, input is refused.
	view := e.req(201, viewer, "POST", "/api/v1/devices/"+d+"/sessions", map[string]any{"mode": "view"})
	c, _, err := websocket.Dial(ctx, wsURL+view["ws_path"].(string), nil)
	if err != nil {
		t.Fatal(err)
	}
	frames, gotErr := 0, false
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"input","event":{"type":"tap","x":10,"y":10}}`))
	for frames < 2 || !gotErr {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("view read (frames=%d gotErr=%v): %v", frames, gotErr, err)
		}
		if typ == websocket.MessageBinary {
			hl := int(b[0])<<8 | int(b[1])
			var h map[string]any
			if json.Unmarshal(b[2:2+hl], &h) != nil || h["ct"] != "image/jpeg" {
				t.Fatalf("bad frame header %q", b[2:2+hl])
			}
			if b[2+hl] != 0xFF || b[3+hl] != 0xD8 {
				t.Fatal("frame payload is not JPEG")
			}
			frames++
		} else if strings.Contains(string(b), "view-only") {
			gotErr = true
		}
	}
	c.Close(websocket.StatusNormalClosure, "")
	// Tickets are single use.
	if _, _, err := websocket.Dial(ctx, wsURL+view["ws_path"].(string), nil); err == nil {
		t.Fatal("stream ticket reuse accepted")
	}

	// Control: input reaches the device and is acknowledged with a recorded step.
	ctl := e.req(201, operator, "POST", "/api/v1/devices/"+d+"/sessions", map[string]any{"mode": "control"})
	c2, _, err := websocket.Dial(ctx, wsURL+ctl["ws_path"].(string), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.CloseNow()
	_ = c2.Write(ctx, websocket.MessageText, []byte(`{"type":"input","event":{"type":"key","key":"home"},"record":true}`))
	_ = c2.Write(ctx, websocket.MessageText, []byte(`{"type":"input","event":{"type":"key","key":"rm -rf"}}`))
	ack, invalid := false, false
	for !ack || !invalid {
		typ, b, err := c2.Read(ctx)
		if err != nil {
			t.Fatalf("control read (ack=%v invalid=%v): %v", ack, invalid, err)
		}
		if typ != websocket.MessageText {
			continue
		}
		s := string(b)
		if strings.Contains(s, "invalid input event") {
			invalid = true
		} else if strings.Contains(s, `"recorded"`) && strings.Contains(s, `"key"`) {
			ack = true
		}
	}
	// A burst far above the per-connection input budget is throttled, not forwarded.
	for i := 0; i < 120; i++ {
		_ = c2.Write(ctx, websocket.MessageText, []byte(`{"type":"input","event":{"type":"tap","x":5,"y":5}}`))
	}
	for limited := false; !limited; {
		_, b, err := c2.Read(ctx)
		if err != nil {
			t.Fatalf("expected a rate-limited input error: %v", err)
		}
		limited = strings.Contains(string(b), "rate limited")
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	e := newEnv(t)
	got429 := false
	for i := 0; i < 15 && !got429; i++ {
		code, out := e.call("", "POST", "/api/v1/auth/login", map[string]any{"email": "nobody@example.invalid", "password": "wrong-password"})
		switch code {
		case 401:
		case 429:
			got429 = true
			if errCode(out) != "rate_limited" {
				t.Fatalf("429 body: %v", out)
			}
		default:
			t.Fatalf("unexpected %d %v", code, out)
		}
	}
	if !got429 {
		t.Fatal("15 failed logins for one account were never throttled")
	}
	// Other accounts from the same client are still served (per-IP budget is larger).
	e.req(200, "", "POST", "/api/v1/auth/login", map[string]any{"email": viewer, "password": "demo-password-123"})
}

func TestSchedulerFiresOnceAndRejectsDuplicates(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-sched", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "sched-a", true, nil)
	e.waitState(admin, d, "running")
	e.installSynthetic(admin, d)
	wf := e.seededWorkflow(admin)
	sch := e.req(201, admin, "POST", "/api/v1/schedules", map[string]any{"name": "nightly", "workflow_id": wf, "cron": "0 3 * * *", "timezone": "UTC",
		"target": map[string]any{"device_ids": []string{d}}, "enabled": true})
	sid := sch["id"].(string)
	// Make it due now.
	e.sysExec(`UPDATE schedules SET next_run_at=date_trunc('minute', now()) - interval '1 minute' WHERE id=$1`, 1, sid)
	var runs []map[string]any
	eventually(t, 15*time.Second, "scheduled run", func() bool {
		runs = items(e.req(200, admin, "GET", "/api/v1/runs?workflow_id="+wf, nil))
		return len(runs) >= 1
	})
	time.Sleep(3 * time.Second) // several scheduler ticks
	runs = items(e.req(200, admin, "GET", "/api/v1/runs?workflow_id="+wf, nil))
	if len(runs) != 1 || runs[0]["trigger"] != "schedule" {
		t.Fatalf("expected exactly one scheduled run, got %v", runs)
	}
	// The (schedule, fire time) uniqueness rejects a second run for the same tick.
	var firedAt time.Time
	var tenant string
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT scheduled_for, tenant_id::text FROM runs WHERE schedule_id=$1`, sid).Scan(&firedAt, &tenant)
	})
	err := e.db.Tenant(context.Background(), tenant, func(tx pgxTx) error {
		_, err := e.s.newRun(context.Background(), tx, tenant, "", "schedule", createRunReq{WorkflowID: wf, Target: RunTarget{DeviceIDs: []string{d}},
			Inputs: map[string]any{"username": "dup"}}, &sid, &firedAt, nil)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected duplicate_run conflict, got %v", err)
	}
	e.waitRun(admin, runs[0]["id"].(string), "succeeded")
}

// TestReadEndpointsSweep calls every list/read endpoint for every role after real activity,
// so SQL errors in rarely exercised queries surface as test failures (not 500s in the UI).
func TestReadEndpointsSweep(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-sweep", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "sweep-a", true, map[string]string{"pool": "sweep"})
	e.waitState(admin, d, "running")
	e.installSynthetic(admin, d)
	wf := e.seededWorkflow(admin)
	runID := e.req(202, operator, "POST", "/api/v1/runs", map[string]any{"workflow_id": wf, "target": map[string]any{"device_ids": []string{d}}})["run_id"].(string)
	e.waitRun(operator, runID, "succeeded")
	e.req(201, admin, "POST", "/api/v1/schedules", map[string]any{"name": "sweep", "workflow_id": wf, "cron": "*/5 * * * *", "timezone": "Europe/Berlin", "target": map[string]any{"labels": map[string]string{"pool": "sweep"}}})
	if err := e.s.recordUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	var opID string
	_ = e.db.System(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT id::text FROM operations LIMIT 1`).Scan(&opID)
	})
	paths := []string{"/api/v1/me", "/api/v1/workers", "/api/v1/capabilities", "/api/v1/profiles", "/api/v1/images", "/api/v1/apps", "/api/v1/integrations",
		"/api/v1/secrets", "/api/v1/devices", "/api/v1/devices?state=running&label=pool=sweep&q=sweep", "/api/v1/devices/" + d, "/api/v1/devices/" + d + "/apps",
		"/api/v1/snapshots", "/api/v1/operations", "/api/v1/operations/" + opID, "/api/v1/ai/proposals", "/api/v1/workflows", "/api/v1/workflows/node-types",
		"/api/v1/workflows/" + wf, "/api/v1/workflows/" + wf + "/versions/1", "/api/v1/runs", "/api/v1/runs?workflow_id=" + wf, "/api/v1/runs/" + runID,
		"/api/v1/schedules", "/api/v1/metrics/summary", "/api/v1/alerts", "/api/v1/alerts?status=open", "/api/v1/usage", "/api/v1/entitlements",
		"/api/v1/users", "/api/v1/settings"}
	for _, user := range []string{"owner@demo.local", admin, operator, viewer, auditor} {
		for _, p := range paths {
			if code, out := e.call(user, "GET", p, nil); code != 200 {
				t.Errorf("GET %s as %s: %d %v", p, user, code, out)
			}
		}
		want := 403
		if user == auditor || user == admin || user == "owner@demo.local" {
			want = 200
		}
		if code, _ := e.call(user, "GET", "/api/v1/audit?action=device.&outcome=success", nil); code != want {
			t.Errorf("audit as %s: %d, want %d", user, code, want)
		}
	}
	if w := e.req(200, viewer, "GET", "/api/v1/workflows/"+wf, nil); w["published_version"] != float64(1) || w["latest_version"] != float64(1) {
		t.Fatalf("workflow detail versions: %v / %v", w["published_version"], w["latest_version"])
	}
	sum := e.req(200, viewer, "GET", "/api/v1/metrics/summary", nil)
	if sum["mock_devices"].(float64) != 1 {
		t.Fatalf("summary: %v", sum)
	}
}

// Regression: concurrent run-device completions must finalise the run exactly once (found by the
// load benchmark: a 25-device run stayed "running" with every device succeeded), and a run left
// non-terminal with all devices terminal must be healed by the dispatcher.
func TestRunFinalisesUnderConcurrentCompletionAndSelfHeals(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-race", nil)
	e.workerOnline(admin, 1)
	var devs []string
	for i := 0; i < 4; i++ {
		devs = append(devs, e.createDevice(admin, fmt.Sprintf("race-%d", i), true, map[string]string{"pool": "race"}))
	}
	for _, d := range devs {
		e.waitState(admin, d, "running")
		e.installSynthetic(operator, d)
	}
	wf := e.seededWorkflow(operator)
	var last string
	for i := 0; i < 5; i++ {
		last = e.req(202, operator, "POST", "/api/v1/runs", map[string]any{"workflow_id": wf, "target": map[string]any{"labels": map[string]string{"pool": "race"}},
			"concurrency": 4, "inputs": map[string]any{"username": "race"}})["run_id"].(string)
		if run := e.waitRun(operator, last, "succeeded", "failed", "partial"); run["status"] != "succeeded" {
			b, _ := json.Marshal(run["devices"])
			t.Fatalf("run %d: %v %s", i, run["status"], b)
		}
	}
	// Simulate a missed aggregation and expect the dispatcher to finalise the run again.
	e.sysExec(`UPDATE runs SET status='running', finished_at=NULL WHERE id=$1`, 1, last)
	e.waitRun(operator, last, "succeeded")
}

// F11 + F01/F15: snapshots only from clean, stopped templates; clone restores a running device;
// a drained worker receives no new placements until undrained.
func TestSnapshotCloneCleanTemplateAndDrain(t *testing.T) {
	e := newEnv(t)
	_, wid := e.startWorker(admin, "w-snap", nil)
	e.workerOnline(admin, 1)

	// A device that used a secret (ran the synthetic login) is not a clean template.
	dirty := e.createDevice(admin, "snap-dirty", true, map[string]string{"pool": "snap"})
	e.waitState(admin, dirty, "running")
	e.installSynthetic(operator, dirty)
	runID := e.req(202, operator, "POST", "/api/v1/runs", map[string]any{"workflow_id": e.seededWorkflow(operator),
		"target": map[string]any{"device_ids": []string{dirty}}, "inputs": map[string]any{"username": "snap"}})["run_id"].(string)
	e.waitRun(operator, runID, "succeeded")
	e.req(202, admin, "POST", "/api/v1/devices/"+dirty+"/actions", map[string]any{"action": "stop"})
	e.waitState(admin, dirty, "stopped")
	if out := e.req(422, admin, "POST", "/api/v1/devices/"+dirty+"/snapshots", map[string]any{"name": "dirty"}); errCode(out) != "not_clean_template" {
		t.Fatalf("dirty snapshot: %v", out)
	}

	// A clean device must be stopped first, then snapshots and clones.
	clean := e.createDevice(admin, "snap-clean", true, nil)
	e.waitState(admin, clean, "running")
	e.req(409, admin, "POST", "/api/v1/devices/"+clean+"/snapshots", map[string]any{"name": "too-early"})
	e.req(202, admin, "POST", "/api/v1/devices/"+clean+"/actions", map[string]any{"action": "stop"})
	e.waitState(admin, clean, "stopped")
	e.req(403, operator, "POST", "/api/v1/devices/"+clean+"/snapshots", map[string]any{"name": "golden"})
	e.req(202, admin, "POST", "/api/v1/devices/"+clean+"/snapshots", map[string]any{"name": "golden"})
	var snapID string
	eventually(t, 10*time.Second, "snapshot ready", func() bool {
		for _, s := range items(e.req(200, viewer, "GET", "/api/v1/snapshots", nil)) {
			if s["name"] == "golden" && s["status"] == "ready" {
				snapID = s["id"].(string)
				return true
			}
		}
		return false
	})
	clone := e.req(202, admin, "POST", "/api/v1/devices/clone", map[string]any{"snapshot_id": snapID, "name": "snap-clone", "labels": map[string]string{"from": "golden"}})
	cloneID, _ := clone["device_id"].(string)
	if cloneID == "" || clone["operation_id"] == nil {
		t.Fatalf("clone response: %v", clone)
	}
	e.waitState(admin, cloneID, "stopped") // restored from the template, not started
	e.req(202, operator, "POST", "/api/v1/devices/"+cloneID+"/actions", map[string]any{"action": "start"})
	e.waitState(admin, cloneID, "running")
	if spec, _ := e.req(200, viewer, "GET", "/api/v1/devices/"+cloneID, nil)["requested_spec"].(map[string]any); spec["fresh_start"] != nil {
		t.Fatalf("a clone is not fresh unless asked: %v", spec)
	}
	// A "fresh on every start" clone: the choice is recorded in its spec and the worker applies it.
	fresh := e.req(202, admin, "POST", "/api/v1/devices/clone", map[string]any{"snapshot_id": snapID, "name": "snap-fresh", "fresh_start": true})["device_id"].(string)
	e.waitState(admin, fresh, "stopped")
	if spec, _ := e.req(200, viewer, "GET", "/api/v1/devices/"+fresh, nil)["requested_spec"].(map[string]any); spec["fresh_start"] != true {
		t.Fatalf("fresh clone spec: %v", spec)
	}
	e.req(202, admin, "POST", "/api/v1/devices/"+fresh+"/actions", map[string]any{"action": "reset"})
	e.waitState(admin, fresh, "stopped")
	if spec, _ := e.req(200, viewer, "GET", "/api/v1/devices/"+fresh, nil)["requested_spec"].(map[string]any); spec["fresh_start"] != true {
		t.Fatalf("a reset must keep fresh start: %v", spec)
	}
	if code, _ := e.call(acmeOwner, "POST", "/api/v1/devices/clone", map[string]any{"snapshot_id": snapID, "name": "steal"}); code != 404 {
		t.Fatalf("cross-tenant clone: %d", code)
	}

	// Reset: a clone goes back to its template (stopped); it needs device.manage; non-clones cannot reset.
	e.req(403, operator, "POST", "/api/v1/devices/"+cloneID+"/actions", map[string]any{"action": "reset"})
	if out := e.req(409, admin, "POST", "/api/v1/devices/"+clean+"/actions", map[string]any{"action": "reset"}); errCode(out) != "no_template" {
		t.Fatalf("reset of a non-clone: %v", out)
	}
	if out := e.req(202, admin, "POST", "/api/v1/devices/"+cloneID+"/actions", map[string]any{"action": "reset"}); out["operation_id"] == nil {
		t.Fatalf("reset response: %v", out)
	}
	e.waitState(admin, cloneID, "stopped")
	var resetAudited bool
	for _, a := range items(e.req(200, admin, "GET", "/api/v1/audit?action=device.reset", nil)) {
		resetAudited = resetAudited || a["action"] == "device.reset"
	}
	if !resetAudited {
		t.Fatal("reset must be audited")
	}
	e.req(404, acmeOwner, "POST", "/api/v1/devices/"+cloneID+"/actions", map[string]any{"action": "reset"})

	// Drain: no new placements; undrain restores them.
	e.req(403, operator, "POST", "/api/v1/workers/"+wid+"/drain", map[string]any{"draining": true})
	e.req(200, admin, "POST", "/api/v1/workers/"+wid+"/drain", map[string]any{"draining": true})
	if out := e.createDeviceExpect(admin, "while-draining", false, nil, 422); errCode(out) != "unsupported_or_no_capacity" {
		t.Fatalf("placement on drained worker: %v", out)
	}
	e.req(200, admin, "POST", "/api/v1/workers/"+wid+"/drain", map[string]any{"draining": false})
	e.createDevice(admin, "after-undrain", false, nil)
}

// TestServerCatalogOffersBothAVDImagesUnapproved: a server tenant gets the arm64 (Mac) and x86_64 (Windows,
// Linux/KVM) real-Android entries, not approved until the tenant's owner approves them.
func TestServerCatalogOffersBothAVDImagesUnapproved(t *testing.T) {
	e := newEnv(t)
	_, out := e.call(admin, "GET", "/api/v1/images", nil)
	got := map[string]map[string]any{}
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		if m["engine"] == "avd" {
			got[m["name"].(string)] = m
		}
	}
	for name, ref := range map[string]string{"android-15-google-play-arm64": AVDImageSourceRef, "android-15-google-play-x86_64": AVDImageSourceRefX86} {
		m := got[name]
		if m == nil || m["source_ref"] != ref || m["approved"] != false {
			t.Fatalf("%s: %v (all avd images: %v)", name, m, got)
		}
	}
}

func TestHardwarePresetProfiles(t *testing.T) {
	e := newEnv(t)
	code, out := e.call(admin, "GET", "/api/v1/hardware-presets", nil)
	if code != 200 || len(out["items"].([]any)) != len(adapters.HardwarePresets) {
		t.Fatalf("presets: %d %v", code, out)
	}
	// Fields left out take the preset's values; a field given overrides it.
	code, p := e.call(admin, "POST", "/api/v1/profiles", map[string]any{"name": "mid-8gb", "preset": "phone-mid", "abi": "arm64-v8a", "ram_mb": 8192})
	mid, _ := adapters.PresetByID("phone-mid")
	if code != 201 || p["preset"] != "phone-mid" || p["ram_mb"] != float64(8192) || p["cpu_cores"] != float64(mid.CPUCores) ||
		p["width"] != float64(mid.Width) || p["height"] != float64(mid.Height) || p["dpi"] != float64(mid.DPI) {
		t.Fatalf("create from preset: %d %v", code, p)
	}
	if code, out := e.call(admin, "POST", "/api/v1/profiles", map[string]any{"name": "bad", "preset": "phone-x", "abi": "arm64-v8a"}); code != 422 {
		t.Fatalf("unknown preset: %d %v", code, out)
	}
	// Without a preset every hardware field is still required.
	if code, out := e.call(admin, "POST", "/api/v1/profiles", map[string]any{"name": "bare", "abi": "arm64-v8a"}); code != 422 {
		t.Fatalf("bare profile: %d %v", code, out)
	}
}

// A device runs the Android version of its image, whatever version its profile was written for.
func TestDeviceTakesAndroidVersionFromImage(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-ver", nil)
	p := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "mid-x86", "preset": "phone-mid", "abi": "x86_64", "android_version": "15"})
	_, img := e.catalog(admin)
	d := e.req(202, admin, "POST", "/api/v1/devices", map[string]any{"name": "ver-1", "profile_id": p["id"], "image_id": img})
	spec := d["device"].(map[string]any)["requested_spec"].(map[string]any)
	if spec["android_version"] != "14" {
		t.Fatalf("requested_spec android_version = %v, want the image's 14", spec["android_version"])
	}
}

// Profiles are editable hardware templates with one default per tenant.
func TestHardwareTemplates(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-tpl", nil)
	_, img := e.catalog(admin)
	// The demo tenant has no default yet: a device must name its template.
	e.req(400, admin, "POST", "/api/v1/devices", map[string]any{"name": "no-tpl", "image_id": img})

	mid, _ := adapters.PresetByID(DefaultPreset)
	a := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": DefaultPreset, "preset": DefaultPreset, "abi": "x86_64"})
	b := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "my-tablet", "abi": "x86_64",
		"cpu_cores": 2, "ram_mb": 3072, "disk_gb": 8, "width": 1200, "height": 1920, "dpi": 240})
	aID, bID := a["id"].(string), b["id"].(string)

	// A device copies the template's hardware: editing the template later leaves it alone.
	d := e.req(202, admin, "POST", "/api/v1/devices", map[string]any{"name": "tpl-1", "profile_id": aID, "image_id": img})
	devID := d["device"].(map[string]any)["id"].(string)
	got := e.req(200, admin, "PATCH", "/api/v1/profiles/"+aID, map[string]any{"ram_mb": 6144, "dpi": 440})
	if got["ram_mb"] != float64(6144) || got["dpi"] != float64(440) || got["cpu_cores"] != float64(mid.CPUCores) || got["device_count"] != float64(1) {
		t.Fatalf("patch: %v", got)
	}
	spec := e.req(200, admin, "GET", "/api/v1/devices/"+devID, nil)["requested_spec"].(map[string]any)
	if spec["ram_mb"] != float64(mid.RAMMB) {
		t.Fatalf("existing device changed with its template: %v", spec)
	}
	e.req(422, admin, "PATCH", "/api/v1/profiles/"+aID, map[string]any{"cpu_cores": 0})
	e.req(409, admin, "PATCH", "/api/v1/profiles/"+aID, map[string]any{"name": "my-tablet"})
	e.req(403, viewer, "PATCH", "/api/v1/profiles/"+aID, map[string]any{"ram_mb": 2048})
	e.req(404, acmeOwner, "PATCH", "/api/v1/profiles/"+aID, map[string]any{"ram_mb": 2048})
	e.req(404, acmeOwner, "POST", "/api/v1/profiles/"+aID+"/default", nil)

	// Reset puts a preset-made template back; a custom one has nothing to go back to.
	got = e.req(200, admin, "POST", "/api/v1/profiles/"+aID+"/reset", nil)
	if got["ram_mb"] != float64(mid.RAMMB) || got["dpi"] != float64(mid.DPI) || got["name"] != DefaultPreset {
		t.Fatalf("reset: %v", got)
	}
	e.req(422, admin, "POST", "/api/v1/profiles/"+bID+"/reset", nil)

	// One default at a time; a device without a template uses it.
	if got := e.req(200, admin, "POST", "/api/v1/profiles/"+aID+"/default", nil); got["is_default"] != true {
		t.Fatalf("default a: %v", got)
	}
	e.req(200, admin, "POST", "/api/v1/profiles/"+bID+"/default", nil)
	defaults := 0
	for _, it := range e.req(200, admin, "GET", "/api/v1/profiles", nil)["items"].([]any) {
		if it.(map[string]any)["is_default"] == true {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("%d default templates, want 1", defaults)
	}
	d2 := e.req(202, admin, "POST", "/api/v1/devices", map[string]any{"name": "tpl-2", "image_id": img})
	if p := d2["device"].(map[string]any)["profile_id"]; p != bID {
		t.Fatalf("device without a template used %v, want the default %s", p, bID)
	}

	// Deleting a default hands it back to the built-in mid-range phone (b is in use, so use a fresh one).
	c := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "spare", "preset": "phone-entry", "abi": "x86_64"})
	e.req(200, admin, "POST", "/api/v1/profiles/"+c["id"].(string)+"/default", nil)
	e.req(204, admin, "DELETE", "/api/v1/profiles/"+c["id"].(string), nil)
	for _, it := range e.req(200, admin, "GET", "/api/v1/profiles", nil)["items"].([]any) {
		m := it.(map[string]any)
		if (m["is_default"] == true) != (m["id"] == aID) {
			t.Fatalf("after deleting the default: %v", m)
		}
	}
}

// A template's peripherals are validated, stored, reset with the preset and copied into a new device's spec.
func TestTemplatePeripherals(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-hw", nil)
	_, img := e.catalog(admin)
	flag, _ := adapters.PresetByID("phone-flagship")

	p := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "flag", "preset": "phone-flagship", "abi": "x86_64"})
	hw := p["hardware"].(map[string]any)
	if hw["refresh_hz"] != float64(120) || hw["cutout"] != "punch_hole" || len(hw["sensors"].([]any)) != len(flag.Peripherals.Sensors) {
		t.Fatalf("preset peripherals not stored: %v", hw)
	}
	id := p["id"].(string)
	bad := map[string]any{"camera_back": "webcam0", "camera_front": "none", "sensors": []string{"x"}, "orientation": "portrait",
		"navigation": "gestures", "cutout": "none", "refresh_hz": 60}
	e.req(422, admin, "PATCH", "/api/v1/profiles/"+id, map[string]any{"hardware": bad})
	good := map[string]any{"camera_back": "emulated", "camera_front": "none", "sensors": []string{"accelerometer"}, "gps": false,
		"battery": true, "audio": false, "keyboard": true, "orientation": "landscape", "navigation": "buttons", "cutout": "none", "refresh_hz": 60}
	got := e.req(200, admin, "PATCH", "/api/v1/profiles/"+id, map[string]any{"hardware": good})["hardware"].(map[string]any)
	if got["navigation"] != "buttons" || got["keyboard"] != true || got["gps"] != false {
		t.Fatalf("patched peripherals: %v", got)
	}
	d := e.req(202, admin, "POST", "/api/v1/devices", map[string]any{"name": "hw-1", "profile_id": id, "image_id": img})
	spec := d["device"].(map[string]any)["requested_spec"].(map[string]any)["hardware"].(map[string]any)
	if spec["orientation"] != "landscape" || spec["camera_front"] != "none" {
		t.Fatalf("device spec peripherals: %v", spec)
	}
	if got := e.req(200, admin, "POST", "/api/v1/profiles/"+id+"/reset", nil)["hardware"].(map[string]any); got["refresh_hz"] != float64(120) || got["navigation"] != "gestures" {
		t.Fatalf("reset peripherals: %v", got)
	}
	// A custom template without peripherals keeps the engines' defaults.
	c := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "bare", "abi": "x86_64", "cpu_cores": 2, "ram_mb": 2048, "disk_gb": 8, "width": 720, "height": 1280, "dpi": 320})
	if c["hardware"] != nil {
		t.Fatalf("custom template got peripherals: %v", c["hardware"])
	}
	// engine_defaults drops a preset's peripherals on create, clears them on edit, and cannot go with hardware.
	nd := e.req(201, admin, "POST", "/api/v1/profiles", map[string]any{"name": "flag-plain", "preset": "phone-flagship", "abi": "x86_64", "engine_defaults": true})
	if nd["hardware"] != nil {
		t.Fatalf("engine_defaults create kept peripherals: %v", nd["hardware"])
	}
	if got := e.req(200, admin, "PATCH", "/api/v1/profiles/"+id, map[string]any{"engine_defaults": true}); got["hardware"] != nil {
		t.Fatalf("engine_defaults patch kept peripherals: %v", got["hardware"])
	}
	e.req(422, admin, "PATCH", "/api/v1/profiles/"+id, map[string]any{"engine_defaults": true, "hardware": good})
}

func TestDeviceConditions(t *testing.T) {
	e := newEnv(t)
	m := mock.New(mock.Options{BootDelay: 30 * time.Millisecond})
	e.startWorker(admin, "w-cond", m)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "cond", false, nil)
	e.waitState(admin, d, "stopped")
	path := "/api/v1/devices/" + d + "/conditions"

	e.req(409, operator, "POST", path, map[string]any{"network": "edge"}) // not running
	e.req(202, operator, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "start"})
	e.waitState(admin, d, "running")
	e.req(422, operator, "POST", path, map[string]any{}) // nothing to change
	e.req(422, operator, "POST", path, map[string]any{"network": "6g", "battery": map[string]any{"level": 101}})
	e.req(403, viewer, "POST", path, map[string]any{"network": "edge"})

	waitOp := func(op string) {
		eventually(t, 10*time.Second, "conditions op", func() bool {
			return e.req(200, operator, "GET", "/api/v1/operations/"+op, nil)["status"] == "succeeded"
		})
	}
	waitOp(e.req(202, operator, "POST", path, map[string]any{"network": "edge", "location": map[string]any{"lat": 13.7563, "lon": 100.5018}})["operation_id"].(string))
	waitOp(e.req(202, operator, "POST", path, map[string]any{"battery": map[string]any{"level": 12, "charging": false}})["operation_id"].(string))
	c := e.req(200, viewer, "GET", "/api/v1/devices/"+d, nil)["conditions"].(map[string]any)
	if c["network"] != "edge" || c["battery"].(map[string]any)["level"] != float64(12) || c["location"].(map[string]any)["lat"] != 13.7563 {
		t.Fatalf("stored conditions: %v", c)
	}
	if got := m.ConditionsOf(d); got.Network != "edge" || got.Battery == nil || got.Location == nil {
		t.Fatalf("worker conditions: %+v", got)
	}
	// Stopping ends them.
	e.req(202, operator, "POST", "/api/v1/devices/"+d+"/actions", map[string]any{"action": "stop"})
	e.waitState(admin, d, "stopped")
	eventually(t, 5*time.Second, "conditions cleared", func() bool {
		return len(e.req(200, viewer, "GET", "/api/v1/devices/"+d, nil)["conditions"].(map[string]any)) == 0
	})
}
