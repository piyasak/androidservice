package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/packages/contracts"
)

// rawWorker speaks the worker protocol directly so tests can misbehave on purpose
// (stale fencing tokens, abandoned leases, cross-tenant claims).
type rawWorker struct {
	e    *env
	id   string
	cred string
	stop context.CancelFunc
	mu   sync.Mutex
}

func (e *env) enrollRaw(admin, name string) *rawWorker {
	e.t.Helper()
	tok := e.req(201, admin, "POST", "/api/v1/workers/enrollment-tokens", map[string]any{"name": name})["token"].(string)
	code, out := e.rawPost("", "/api/v1/worker/enroll", contracts.EnrollRequest{Token: tok, Name: name, OS: "linux", Arch: "x86_64", Version: "test"})
	if code != 201 && code != 200 {
		e.t.Fatalf("enroll: %d %s", code, out)
	}
	var er contracts.EnrollResponse
	_ = json.Unmarshal(out, &er)
	w := &rawWorker{e: e, id: er.WorkerID, cred: er.Credential}
	return w
}

func (e *env) rawPost(cred, path string, body any) (int, []byte) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.ts.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if cred != "" {
		req.Header.Set("Authorization", "Worker "+cred)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, rb
}

func (w *rawWorker) heartbeat() int {
	caps := mock.New(mock.Options{}).Probe(context.Background())
	code, _ := w.e.rawPost(w.cred, "/api/v1/worker/heartbeat", contracts.HeartbeatRequest{Version: "test", OS: "linux", Arch: "x86_64",
		Resources:    contracts.Resources{CPUCount: 4, MemTotalMB: 65536, MemAvailableMB: 65536, DiskFreeMB: 100000, SchedulableMemMB: 65536, Simulated: true, ReservePct: 20},
		Capabilities: []adapters.Capabilities{caps}})
	return code
}

// keepAlive heartbeats until stopped.
func (w *rawWorker) keepAlive() {
	ctx, cancel := context.WithCancel(context.Background())
	w.stop = cancel
	w.heartbeat()
	go func() {
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				w.heartbeat()
			}
		}
	}()
	w.e.t.Cleanup(cancel)
}

func (w *rawWorker) claim() *contracts.Operation {
	code, b := w.e.rawPost(w.cred, "/api/v1/worker/operations/claim?wait=3", struct{}{})
	if code == 204 {
		return nil
	}
	if code != 200 {
		w.e.t.Fatalf("claim: %d %s", code, b)
	}
	var out struct {
		Operation *contracts.Operation `json:"operation"`
	}
	_ = json.Unmarshal(b, &out)
	return out.Operation
}

func (w *rawWorker) complete(op *contracts.Operation, token int64, status string) int {
	req := contracts.CompleteRequest{FencingToken: token, Status: status}
	if status == "failed" {
		req.ErrorCode, req.ErrorMessage = "internal", "test failure"
	}
	if op.Kind == contracts.OpDeviceCreate || op.Kind == contracts.OpDeviceStop {
		req.Observed = &adapters.Observed{ID: op.DeviceID, State: adapters.StateStopped}
	}
	code, _ := w.e.rawPost(w.cred, "/api/v1/worker/operations/"+op.ID+"/complete", req)
	return code
}

func TestStaleFencingAndLeaseExpiry(t *testing.T) {
	e := newEnv(t)
	w := e.enrollRaw("admin@demo.local", "raw-1")
	w.keepAlive()
	id := e.createDevice("admin@demo.local", "fence-1", false, nil)

	op := w.claim()
	if op == nil || op.Kind != contracts.OpDeviceCreate || op.DeviceID != id {
		t.Fatalf("expected device.create claim, got %+v", op)
	}
	if code := w.complete(op, op.FencingToken+1000, "succeeded"); code != 409 {
		t.Fatalf("forged fencing token: expected 409, got %d", code)
	}
	// Abandon the lease: the reconciler requeues the idempotent op with a new fencing token.
	var op2 *contracts.Operation
	eventually(t, 15*time.Second, "requeued claim after lease expiry", func() bool {
		op2 = w.claim()
		return op2 != nil
	})
	if op2.ID != op.ID || op2.FencingToken <= op.FencingToken || op2.Attempt < 2 {
		t.Fatalf("expected same op re-claimed with higher token and attempt, got %+v (old token %d)", op2, op.FencingToken)
	}
	if code := w.complete(op, op.FencingToken, "succeeded"); code != 409 {
		t.Fatalf("stale completion after lease expiry: expected 409, got %d", code)
	}
	if code := w.complete(op2, op2.FencingToken, "succeeded"); code != 200 {
		t.Fatalf("current holder completion: expected 200, got %d", code)
	}
	e.waitState("admin@demo.local", id, "stopped")
}

func TestCrossTenantWorkerCannotTouchOtherTenantOps(t *testing.T) {
	e := newEnv(t)
	demo := e.enrollRaw("admin@demo.local", "raw-demo")
	demo.keepAlive()
	acme := e.enrollRaw("owner@acme.local", "raw-acme")
	acme.keepAlive()
	e.createDevice("admin@demo.local", "tenant-dev", false, nil)
	if op := acme.claim(); op != nil {
		t.Fatalf("acme worker claimed a demo operation: %+v", op)
	}
	op := demo.claim()
	if op == nil {
		t.Fatal("demo worker got no operation")
	}
	if code := acme.complete(op, op.FencingToken, "succeeded"); code != 404 && code != 409 {
		t.Fatalf("acme worker completing demo op: expected 404/409, got %d", code)
	}
	if code := demo.complete(op, op.FencingToken, "succeeded"); code != 200 {
		t.Fatalf("owner completion: %d", code)
	}
}

func TestEnrollmentTokenRules(t *testing.T) {
	e := newEnv(t)
	tok := e.req(201, "admin@demo.local", "POST", "/api/v1/workers/enrollment-tokens", map[string]any{"name": "once"})["token"].(string)
	n := 0
	enroll := func(tok string) int {
		n++
		code, _ := e.rawPost("", "/api/v1/worker/enroll", contracts.EnrollRequest{Token: tok, Name: "enroll-" + string(rune('a'+n)), OS: "linux", Arch: "x86_64"})
		return code
	}
	if c := enroll(tok); c != 201 && c != 200 {
		t.Fatalf("first enroll: %d", c)
	}
	if c := enroll(tok); c != 401 {
		t.Fatalf("reused token: expected 401, got %d", c)
	}
	if c := enroll("dfe_not-a-real-token"); c != 401 {
		t.Fatalf("unknown token: expected 401, got %d", c)
	}
	tok2 := e.req(201, "admin@demo.local", "POST", "/api/v1/workers/enrollment-tokens", map[string]any{"name": "expired"})["token"].(string)
	e.sysExec(`UPDATE enrollment_tokens SET expires_at=now()-interval '1 minute' WHERE name='expired'`, 1)
	if c := enroll(tok2); c != 401 {
		t.Fatalf("expired token: expected 401, got %d", c)
	}
	// Revoked worker credentials stop working immediately.
	w := e.enrollRaw("admin@demo.local", "to-revoke")
	if c := w.heartbeat(); c != 200 {
		t.Fatalf("heartbeat: %d", c)
	}
	e.req(200, "admin@demo.local", "POST", "/api/v1/workers/"+w.id+"/revoke", nil)
	if c := w.heartbeat(); c != 401 {
		t.Fatalf("revoked worker heartbeat: expected 401, got %d", c)
	}
	// A viewer may not mint enrollment tokens.
	e.req(403, "viewer@demo.local", "POST", "/api/v1/workers/enrollment-tokens", map[string]any{"name": "nope"})
}
