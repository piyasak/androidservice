package localcore

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"

	"github.com/piyasak/androidservice/services/control-plane/internal/server"
)

// The test runs the real embedded PostgreSQL (downloaded and cached on first use), the control plane in
// local mode and the in-process mock worker: the same core the desktop app runs.

type harness struct {
	t *testing.T
	c *Core
}

func (h *harness) call(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		req.Header.Set("Idempotency-Key", time.Now().Format(time.RFC3339Nano)+path)
	}
	rec := httptest.NewRecorder()
	h.c.UIHandler().ServeHTTP(rec, req)
	out := map[string]any{}
	b := rec.Body.Bytes()
	if len(b) > 0 && b[0] == '{' {
		_ = json.Unmarshal(b, &out)
	} else if len(b) > 0 && b[0] == '[' {
		var arr []any
		_ = json.Unmarshal(b, &arr)
		out["items"] = arr
	} else {
		out["body"] = string(b)
	}
	return rec.Code, out
}

func (h *harness) req(want int, method, path string, body any) map[string]any {
	h.t.Helper()
	code, out := h.call(method, path, body)
	if code != want {
		h.t.Fatalf("%s %s: expected %d, got %d: %v", method, path, want, code, out)
	}
	return out
}

func items(out map[string]any) []map[string]any {
	var res []map[string]any
	arr, _ := out["items"].([]any)
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			res = append(res, m)
		}
	}
	return res
}

func eventually(t *testing.T, timeout time.Duration, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (h *harness) findID(path, field, value string) string {
	h.t.Helper()
	for _, it := range items(h.req(200, "GET", path, nil)) {
		if it[field] == value {
			return it["id"].(string)
		}
	}
	h.t.Fatalf("%s: no item with %s=%s", path, field, value)
	return ""
}

func (h *harness) workerOnline() {
	h.t.Helper()
	eventually(h.t, 20*time.Second, "embedded worker online", func() bool {
		for _, w := range items(h.req(200, "GET", "/api/v1/workers", nil)) {
			if w["status"] == "online" {
				return true
			}
		}
		return false
	})
}

var webFS = fstest.MapFS{
	"index.html":    {Data: []byte("<!doctype html><title>DroidFleet</title>")},
	"assets/app.js": {Data: []byte("console.log(1)")},
}

func start(t *testing.T, dir string) *harness {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute) // first run downloads PostgreSQL
	defer cancel()
	c, err := Start(ctx, Options{DataDir: dir, WebFS: webFS, MockBootDelay: 50 * time.Millisecond, Logs: io.Discard})
	if err != nil {
		t.Fatalf("start core: %v", err)
	}
	return &harness{t: t, c: c}
}

func TestDesktopCoreEndToEnd(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)
	stopped := false
	defer func() {
		if !stopped {
			_ = h.c.Close()
		}
	}()

	// Local mode is advertised, password login is off, the owner is implicit.
	cfg := h.req(200, "GET", "/api/v1/auth/config", nil)
	if cfg["local_mode"] != true || cfg["ws_base"] != "ws://"+h.c.WSAddr() {
		t.Fatalf("auth config: %v", cfg)
	}
	h.req(400, "POST", "/api/v1/auth/login", map[string]any{"email": "owner@desktop.local", "password": "x"})
	me := h.req(200, "GET", "/api/v1/me", nil)
	if u, _ := me["user"].(map[string]any); u == nil || u["email"] != "owner@desktop.local" {
		t.Fatalf("me: %v", me)
	}

	// Worker protocol and metrics are not reachable through the UI handler.
	h.req(404, "POST", "/api/v1/worker/heartbeat", map[string]any{})
	h.req(404, "GET", "/metrics", nil)

	// UI assets with SPA fallback.
	if out := h.req(200, "GET", "/devices/abc", nil); !strings.Contains(out["body"].(string), "<title>DroidFleet</title>") {
		t.Fatalf("SPA fallback: %v", out)
	}
	if out := h.req(200, "GET", "/assets/app.js", nil); out["body"] != "console.log(1)" {
		t.Fatalf("asset: %v", out)
	}
	rec := httptest.NewRecorder()
	h.c.UIHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' ws://"+h.c.WSAddr()+";") || strings.Contains(csp, "ws:;") {
		t.Fatalf("UI CSP must allow exactly the loopback WebSocket: %q", csp)
	}

	// The database role the control plane uses cannot bypass row-level security; PostgreSQL is loopback-only.
	var super, bypass bool
	if err := h.c.db.Pool.QueryRow(context.Background(), `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&super, &bypass); err != nil {
		t.Fatal(err)
	}
	if super || bypass {
		t.Fatalf("application role: superuser=%v bypassrls=%v", super, bypass)
	}
	var listen, sockets string
	su, err := pgx.Connect(context.Background(), h.c.pg.superURL) // these settings are only visible to a superuser
	if err != nil {
		t.Fatal(err)
	}
	err = su.QueryRow(context.Background(), `SELECT current_setting('listen_addresses'), current_setting('unix_socket_directories')`).Scan(&listen, &sockets)
	_ = su.Close(context.Background())
	if err != nil || listen != "127.0.0.1" || sockets != "" {
		t.Fatalf("postgres listen_addresses=%q unix_socket_directories=%q err=%v", listen, sockets, err)
	}

	// Mock device from the built-in catalog, synthetic app, demo workflow.
	h.workerOnline()
	// Only profiles this computer's CPU runs: the hardware presets and the real-Android phone profile.
	hostABI := map[string]string{"amd64": "x86_64", "arm64": "arm64-v8a"}[runtime.GOARCH]
	presets := map[string]bool{}
	for _, p := range items(h.req(200, "GET", "/api/v1/profiles", nil)) {
		if p["abi"] != hostABI {
			t.Fatalf("desktop catalog offers a profile for another CPU: %v", p)
		}
		if p["preset"] != "" {
			presets[p["preset"].(string)] = true
		}
	}
	for _, hp := range adapters.HardwarePresets {
		if !presets[hp.ID] {
			t.Fatalf("hardware preset %s missing from the desktop catalog (have %v)", hp.ID, presets)
		}
	}
	profile := h.findID("/api/v1/profiles", "name", "phone-mid")
	// The mid-range phone is the default template, and the owner can delete a built-in one.
	for _, p := range items(h.req(200, "GET", "/api/v1/profiles", nil)) {
		if (p["is_default"] == true) != (p["id"] == profile) {
			t.Fatalf("default template: %v", p)
		}
	}
	h.req(204, "DELETE", "/api/v1/profiles/"+h.findID("/api/v1/profiles", "name", "tablet-10"), nil)
	image := h.findID("/api/v1/images", "name", "mock-android-14-"+map[string]string{"x86_64": "x86_64", "arm64-v8a": "arm64"}[hostABI])
	// Phase 2: besides mock images, only the built-in avd entry (real Android, downloaded by the owner).
	for _, im := range items(h.req(200, "GET", "/api/v1/images", nil)) {
		if im["engine"] != "mock" && (im["engine"] != "avd" || im["source_ref"] != hostAVDRef()) {
			t.Fatalf("unexpected non-mock image in the desktop catalog: %v", im)
		}
	}
	// No template named: the default one.
	dev := h.req(202, "POST", "/api/v1/devices", map[string]any{"name": "desk-1", "image_id": image, "start": true})
	if p := dev["device"].(map[string]any)["profile_id"]; p != profile {
		t.Fatalf("device template = %v, want the default %s", p, profile)
	}
	devID := dev["device"].(map[string]any)["id"].(string)
	if eng := dev["device"].(map[string]any)["engine"]; eng != "mock" {
		t.Fatalf("device engine = %v, want mock", eng)
	}
	eventually(t, 20*time.Second, "device running", func() bool {
		return h.req(200, "GET", "/api/v1/devices/"+devID, nil)["state"] == "running"
	})
	app := h.findID("/api/v1/apps", "package_name", "com.droidfleet.synthetic")
	h.req(202, "POST", "/api/v1/devices/"+devID+"/apps", map[string]any{"app_id": app})
	eventually(t, 20*time.Second, "synthetic app installed", func() bool {
		for _, a := range items(h.req(200, "GET", "/api/v1/devices/"+devID+"/apps", nil)) {
			if a["package_name"] == "com.droidfleet.synthetic" && a["status"] == "installed" {
				return true
			}
		}
		return false
	})
	wf := h.findID("/api/v1/workflows", "name", "Synthetic login and add items")
	runID := h.req(202, "POST", "/api/v1/runs", map[string]any{"workflow_id": wf, "target": map[string]any{"device_ids": []string{devID}},
		"inputs": map[string]any{"username": "desktop"}})["run_id"].(string)
	var run map[string]any
	eventually(t, 60*time.Second, "run finished", func() bool {
		run = h.req(200, "GET", "/api/v1/runs/"+runID, nil)
		return run["status"] == "succeeded" || run["status"] == "failed"
	})
	if run["status"] != "succeeded" {
		t.Fatalf("run: %v", run)
	}

	// Live view over the loopback WebSocket listener, from the webview origin.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess := h.req(201, "POST", "/api/v1/devices/"+devID+"/sessions", map[string]any{"mode": "view"})
	hdr := http.Header{"Origin": []string{"wails://wails"}}
	conn, _, err := websocket.Dial(ctx, "ws://"+h.c.WSAddr()+sess["ws_path"].(string), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("stream dial: %v", err)
	}
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("stream read: %v", err)
		}
		if typ == websocket.MessageBinary {
			hl := int(b[0])<<8 | int(b[1])
			if b[2+hl] != 0xFF || b[3+hl] != 0xD8 {
				t.Fatal("frame payload is not JPEG")
			}
			break
		}
	}
	conn.Close(websocket.StatusNormalClosure, "")

	// Loopback listener guards: other origins, other Host headers and other paths are refused.
	sess2 := h.req(201, "POST", "/api/v1/devices/"+devID+"/sessions", map[string]any{"mode": "view"})
	if _, resp, err := websocket.Dial(ctx, "ws://"+h.c.WSAddr()+sess2["ws_path"].(string),
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{"http://evil.example"}}}); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("foreign origin not refused: err=%v resp=%v", err, resp)
	}
	if _, resp, err := websocket.Dial(ctx, "ws://"+h.c.WSAddr()+sess2["ws_path"].(string), nil); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("missing origin not refused: err=%v resp=%v", err, resp)
	}
	rq, _ := http.NewRequest("GET", "http://"+h.c.WSAddr()+"/api/v1/events", nil)
	rq.Host = "rebind.example:80"
	rq.Header.Set("Origin", "wails://wails")
	if resp, err := http.DefaultClient.Do(rq); err != nil || resp.StatusCode != 403 {
		t.Fatalf("foreign Host not refused: %v %v", err, resp)
	}
	for _, p := range []string{"/api/v1/me", "/api/v1/devices", "/metrics", "/"} {
		rq, _ := http.NewRequest("GET", "http://"+h.c.WSAddr()+p, nil)
		rq.Header.Set("Origin", "wails://wails")
		if resp, err := http.DefaultClient.Do(rq); err != nil || resp.StatusCode != 404 {
			t.Fatalf("loopback listener serves %s: %v %v", p, err, resp)
		}
	}

	// Secrets file is owner-only.
	if st, err := os.Stat(dir + "/local-secrets.json"); err != nil || (st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("local secrets permissions: %v %v", st, err)
	}

	// Restart on the same data directory: same owner, the device is still there, the worker comes back.
	owner := h.c.Owner()
	if err := h.c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	stopped = true
	h2 := start(t, dir)
	defer h2.c.Close()
	if h2.c.Owner() != owner {
		t.Fatalf("owner changed across restart: %v vs %v", h2.c.Owner(), owner)
	}
	h2.req(200, "GET", "/api/v1/devices/"+devID, nil)
	for _, p := range items(h2.req(200, "GET", "/api/v1/profiles", nil)) {
		if p["name"] == "tablet-10" {
			t.Fatal("a deleted built-in template came back after restart")
		}
	}
	h2.workerOnline()
	if n := len(items(h2.req(200, "GET", "/api/v1/workers", nil))); n != 1 {
		t.Fatalf("expected the stored worker credential to be reused, got %d workers", n)
	}
	if got := h2.req(200, "GET", "/api/v1/runs/"+runID, nil)["status"]; got != "succeeded" {
		t.Fatalf("run status after restart: %v", got)
	}
}

func TestStartRequiresDataDir(t *testing.T) {
	if _, err := Start(context.Background(), Options{}); err == nil {
		t.Fatal("expected an error without DataDir")
	}
}

// TestDesktopCoreRealAndroid drives a REAL Android 15 emulator through the desktop core's API: create from
// the built-in avd catalog entry, boot, stream frames, stop, start from the snapshot, delete. Opt-in:
// AVD_INTEGRATION=1 on a host with the Android SDK and the image installed.
func TestDesktopCoreRealAndroid(t *testing.T) {
	if os.Getenv("AVD_INTEGRATION") != "1" {
		t.Skip("set AVD_INTEGRATION=1 to boot a real emulator through the desktop core")
	}
	h := start(t, t.TempDir())
	defer func() { _ = h.c.Close() }()
	h.workerOnline()
	profile := h.findID("/api/v1/profiles", "name", hostAVDProfile())
	image := h.findID("/api/v1/images", "name", hostAVDImage())
	t0 := time.Now()
	dev := h.req(202, "POST", "/api/v1/devices", map[string]any{"name": "real-1", "profile_id": profile, "image_id": image, "start": true})
	d := dev["device"].(map[string]any)
	devID := d["id"].(string)
	if d["engine"] != "avd" || d["is_mock"] != false {
		t.Fatalf("device must be real avd: %v", d)
	}
	eventually(t, 5*time.Minute, "real device running", func() bool {
		return h.req(200, "GET", "/api/v1/devices/"+devID, nil)["state"] == "running"
	})
	t.Logf("create + cold boot through the desktop API: %s", time.Since(t0).Round(100*time.Millisecond))

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	sess := h.req(201, "POST", "/api/v1/devices/"+devID+"/sessions", map[string]any{"mode": "view"})
	conn, _, err := websocket.Dial(ctx, "ws://"+h.c.WSAddr()+sess["ws_path"].(string),
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{"wails://wails"}}})
	if err != nil {
		t.Fatalf("stream dial: %v", err)
	}
	conn.SetReadLimit(16 << 20) // real 1080x2400 frames are far above the client's 32 KiB default
	largest := []byte(nil)
	for frames := 0; frames < 5; {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("stream read: %v", err)
		}
		if typ == websocket.MessageBinary && len(b) > 1000 {
			frames++
			t.Logf("live frame %d: %d bytes", frames, len(b))
			if len(b) > len(largest) {
				largest = b
			}
		}
	}
	if out := os.Getenv("AVD_FRAME_OUT"); out != "" {
		_ = os.WriteFile(out, largest, 0o600)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")

	h.req(202, "POST", "/api/v1/devices/"+devID+"/actions", map[string]any{"action": "stop"})
	eventually(t, 2*time.Minute, "device stopped", func() bool {
		return h.req(200, "GET", "/api/v1/devices/"+devID, nil)["state"] == "stopped"
	})
	t0 = time.Now()
	h.req(202, "POST", "/api/v1/devices/"+devID+"/actions", map[string]any{"action": "start"})
	eventually(t, 2*time.Minute, "device running again", func() bool {
		return h.req(200, "GET", "/api/v1/devices/"+devID, nil)["state"] == "running"
	})
	t.Logf("snapshot start through the desktop API: %s", time.Since(t0).Round(100*time.Millisecond))

	h.req(202, "DELETE", "/api/v1/devices/"+devID+"?confirm=real-1", nil)
	eventually(t, 2*time.Minute, "device deleted", func() bool {
		return h.req(200, "GET", "/api/v1/devices/"+devID, nil)["state"] == "deleted"
	})
}

// TestDesktopCoreRealTemplate: golden device -> snapshot -> clone -> start -> reset, through the desktop API
// with a REAL emulator. Opt-in: AVD_INTEGRATION=1.
func TestDesktopCoreRealTemplate(t *testing.T) {
	if os.Getenv("AVD_INTEGRATION") != "1" {
		t.Skip("set AVD_INTEGRATION=1 to boot a real emulator through the desktop core")
	}
	h := start(t, t.TempDir())
	defer func() { _ = h.c.Close() }()
	h.workerOnline()
	profile := h.findID("/api/v1/profiles", "name", hostAVDProfile())
	image := h.findID("/api/v1/images", "name", hostAVDImage())
	state := func(id string) any { return h.req(200, "GET", "/api/v1/devices/"+id, nil)["state"] }
	timed := func(what string, limit time.Duration, fn func() bool) {
		t0 := time.Now()
		eventually(t, limit, what, fn)
		t.Logf("%s: %s", what, time.Since(t0).Round(100*time.Millisecond))
	}
	gold := h.req(202, "POST", "/api/v1/devices", map[string]any{"name": "gold", "profile_id": profile, "image_id": image, "start": true})["device"].(map[string]any)["id"].(string)
	timed("golden device running", 5*time.Minute, func() bool { return state(gold) == "running" })
	h.req(202, "POST", "/api/v1/devices/"+gold+"/actions", map[string]any{"action": "stop"})
	timed("golden device stopped", 2*time.Minute, func() bool { return state(gold) == "stopped" })
	h.req(202, "POST", "/api/v1/devices/"+gold+"/snapshots", map[string]any{"name": "golden"})
	var snapID string
	timed("template ready", 2*time.Minute, func() bool {
		for _, s := range items(h.req(200, "GET", "/api/v1/snapshots", nil)) {
			if s["name"] == "golden" && s["status"] == "ready" {
				snapID = s["id"].(string)
				return true
			}
			if s["name"] == "golden" && s["status"] == "failed" {
				t.Fatalf("snapshot failed: %v", s)
			}
		}
		return false
	})
	clone := h.req(202, "POST", "/api/v1/devices/clone", map[string]any{"snapshot_id": snapID, "name": "clone-1"})["device_id"].(string)
	timed("clone ready (stopped)", 3*time.Minute, func() bool { return state(clone) == "stopped" })
	h.req(202, "POST", "/api/v1/devices/"+clone+"/actions", map[string]any{"action": "start"})
	timed("clone running", 2*time.Minute, func() bool { return state(clone) == "running" })
	if d := h.req(200, "GET", "/api/v1/devices/"+clone, nil); d["from_snapshot_id"] != snapID || d["engine"] != "avd" {
		t.Fatalf("clone: %v", d)
	}
	h.req(202, "POST", "/api/v1/devices/"+clone+"/actions", map[string]any{"action": "reset"})
	timed("clone reset (stopped)", 3*time.Minute, func() bool {
		d := h.req(200, "GET", "/api/v1/devices/"+clone, nil)
		if d["state"] == "error" {
			t.Fatalf("reset failed: %v", d["last_error"])
		}
		return d["state"] == "stopped"
	})
	for _, id := range []string{clone, gold} {
		name := h.req(200, "GET", "/api/v1/devices/"+id, nil)["name"].(string)
		h.req(202, "DELETE", "/api/v1/devices/"+id+"?confirm="+name, nil)
	}
}

// The desktop catalog offers the real-Android entry for this computer's CPU only.
func hostAVDRef() string {
	if runtime.GOARCH == "amd64" {
		return server.AVDImageSourceRefX86
	}
	return server.AVDImageSourceRef
}

func hostAVDProfile() string {
	if runtime.GOARCH == "amd64" {
		return "phone-x86_64"
	}
	return "phone-arm64"
}

func hostAVDImage() string {
	if runtime.GOARCH == "amd64" {
		return "android-15-google-play-x86_64"
	}
	return "android-15-google-play-arm64"
}
