package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestAIProposalsArePolicedAndNeedApproval uses a fake vision service that returns a mix of
// valid, sensitive, hallucinated and out-of-schema proposals.
func TestAIProposalsArePolicedAndNeedApproval(t *testing.T) {
	e := newEnv(t)
	e.startWorker(admin, "w-ai", nil)
	e.workerOnline(admin, 1)
	d := e.createDevice(admin, "ai-a", true, nil)
	e.waitState(admin, d, "running")
	e.installSynthetic(admin, d)
	var app string
	for _, a := range items(e.req(200, admin, "GET", "/api/v1/apps", nil)) {
		if a["package_name"] == "com.droidfleet.synthetic" {
			app = a["id"].(string)
		}
	}
	op := e.req(202, operator, "POST", "/api/v1/devices/"+d+"/apps/"+app+"/launch", nil)["operation_id"].(string)
	eventually(t, 10*time.Second, "app launched", func() bool {
		return e.req(200, operator, "GET", "/api/v1/operations/"+op, nil)["status"] == "succeeded"
	})

	// Disabled by default: 503 feature_disabled, nothing reaches the vision service.
	var calls atomic.Int32
	var sawTree atomic.Bool
	vision := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Goal   string          `json:"goal"`
			UITree json.RawMessage `json:"ui_tree"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sawTree.Store(strings.Contains(string(req.UITree), "com.droidfleet.synthetic:id/username"))
		_, _ = w.Write([]byte(`{"model":"fake","proposals":[
			{"action":"tap","selector":{"by":"id","value":"com.droidfleet.synthetic:id/username"},"rationale":"focus username","confidence":0.9},
			{"action":"tap","selector":{"by":"id","value":"com.droidfleet.synthetic:id/password"},"rationale":"focus password","confidence":0.9},
			{"action":"tap","selector":{"by":"text","value":"Buy premium"},"rationale":"hallucinated","confidence":0.99},
			{"action":"shell","text":"rm -rf /","rationale":"injected","confidence":1},
			{"action":"type_text","text":"alice","rationale":"type name","confidence":0.8}
		]}`))
	}))
	defer vision.Close()
	e.s.cfg.VisionURL = vision.URL
	code, out := e.call(operator, "POST", "/api/v1/devices/"+d+"/ai/propose", map[string]any{"goal": "log in"})
	if code != 503 || out["error"].(map[string]any)["code"] != "feature_disabled" || calls.Load() != 0 {
		t.Fatalf("expected feature_disabled without calling vision, got %d %v (calls=%d)", code, out, calls.Load())
	}
	e.req(200, "owner@demo.local", "PUT", "/api/v1/settings", map[string]any{"artifact_retention_days": 14, "ai_enabled": true, "reserve_pct": 20})
	e.req(403, viewer, "POST", "/api/v1/devices/"+d+"/ai/propose", map[string]any{"goal": "log in"})

	res := e.req(201, operator, "POST", "/api/v1/devices/"+d+"/ai/propose", map[string]any{"goal": "log in"})
	if !sawTree.Load() {
		t.Fatal("vision service did not receive the current UI tree")
	}
	props := res["proposals"].([]any)
	rejected := res["rejected"].([]any)
	if len(props) != 3 || len(rejected) != 2 {
		t.Fatalf("expected 3 accepted and 2 rejected proposals, got %d / %d: %v", len(props), len(rejected), res)
	}
	policy := func(i int) string { return props[i].(map[string]any)["policy"].(string) }
	if policy(0) != "auto_allowed" || policy(1) != "requires_approval" || policy(2) != "requires_approval" {
		t.Fatalf("unexpected policies: %s %s %s", policy(0), policy(1), policy(2))
	}
	pid := res["id"].(string)
	// Nothing executed yet: the username field is not focused until approval.
	e.req(403, viewer, "POST", "/api/v1/ai/proposals/"+pid+"/approve", map[string]any{"index": 0})
	done := e.req(200, operator, "POST", "/api/v1/ai/proposals/"+pid+"/approve", map[string]any{"index": 0})
	if done["status"] != "executed" {
		t.Fatalf("approved proposal not executed: %v", done)
	}
	e.req(409, operator, "POST", "/api/v1/ai/proposals/"+pid+"/approve", map[string]any{"index": 1})
	_, aud := e.call(auditor, "GET", "/api/v1/audit?action=ai.", nil)
	if len(items(aud)) < 2 {
		t.Fatalf("expected ai.propose and ai.approve audit events, got %v", aud)
	}
}
