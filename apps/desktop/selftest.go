package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	goruntime "runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// selfTest drives the real window: the script below runs inside the webview, uses the UI's own fetch and
// WebSocket paths (asset server -> in-process core; loopback WebSocket from the webview origin), and reports
// back through a bound Go method. CI runs it on macOS, Windows and Linux runners.
type selfTest struct {
	out  string
	mu   sync.Mutex
	done bool
	ok   bool
}

func newSelfTest(out string) *selfTest { return &selfTest{out: out} }

func (t *selfTest) exitCode() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done && t.ok {
		return 0
	}
	return 1
}

func (t *selfTest) write(ctx context.Context, rep map[string]any, ok bool) {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return
	}
	t.done, t.ok = true, ok
	t.mu.Unlock()
	rep["os"], rep["arch"], rep["ok"] = goruntime.GOOS, goruntime.GOARCH, ok
	b, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(t.out, b, 0o644); err != nil {
		slog.Error("selftest report", "err", err)
	}
	slog.Info("selftest finished", "ok", ok)
	runtime.Quit(ctx)
}

func (t *selfTest) fail(ctx context.Context, msg string) {
	t.write(ctx, map[string]any{"error": msg}, false)
}

func (t *selfTest) report(ctx context.Context, sh *shell, raw string) {
	rep := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.fail(ctx, "bad report: "+err.Error())
		return
	}
	sh.mu.RLock()
	rep["core_startup_ms"] = sh.readyAt.Sub(sh.started).Milliseconds()
	sh.mu.RUnlock()
	ok, _ := rep["ok"].(bool)
	t.write(ctx, rep, ok)
}

func (t *selfTest) watchdog(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(8 * time.Minute):
		t.fail(ctx, "self-test timed out (no report from the page)")
	}
}

// selftestJS is idempotent per page: it ignores the splash page and runs at most once per document.
const selftestJS = `(async () => {
  if (window.__dfSelftest || document.getElementById('df-splash')) return;
  window.__dfSelftest = true;
  const t0 = performance.now();
  const r = { ok: false, steps: [], origin: location.origin, user_agent: navigator.userAgent };
  const step = (name, extra) => r.steps.push(Object.assign({ name, ms: Math.round(performance.now() - t0) }, extra || {}));
  const sleep = (ms) => new Promise((res) => setTimeout(res, ms));
  const list = (d) => (Array.isArray(d) ? d : (d && d.items) || []);
  async function until(what, fn, timeout) {
    const end = Date.now() + (timeout || 60000);
    let last;
    while (Date.now() < end) {
      try { const v = await fn(); if (v) return v; } catch (e) { last = e; }
      await sleep(250);
    }
    throw new Error('timeout waiting for ' + what + (last ? ' (' + last.message + ')' : ''));
  }
  async function api(method, path, body) {
    const headers = { 'Content-Type': 'application/json' };
    if (method !== 'GET') headers['Idempotency-Key'] = crypto.randomUUID();
    const resp = await fetch('/api/v1' + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await resp.text();
    let data; try { data = JSON.parse(text); } catch (e) { data = text; }
    if (!resp.ok) throw new Error(method + ' ' + path + ' -> ' + resp.status + ' ' + String(text).slice(0, 300));
    return data;
  }
  function wsFirst(url, binary) {
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(url);
      ws.binaryType = 'arraybuffer';
      const to = setTimeout(() => { ws.close(); reject(new Error('websocket timeout: ' + url.split('?')[0])); }, 20000);
      const finish = (v) => { clearTimeout(to); ws.close(); resolve(v); };
      ws.onerror = () => { clearTimeout(to); reject(new Error('websocket error: ' + url.split('?')[0])); };
      if (!binary) ws.onopen = () => finish(true);
      ws.onmessage = (m) => { if (binary && typeof m.data !== 'string') finish(m.data.byteLength); };
    });
  }
  try {
    await until('desktop UI rendered without a login screen', () => document.querySelector('[data-testid=desktop-footer]'), 90000);
    if (document.querySelector('input[type=password]')) throw new Error('login form is visible');
    step('ui_rendered', { path: location.pathname, nav: Array.from(document.querySelectorAll('nav[aria-label=Main] a')).map((a) => a.textContent.trim()) });
    const cfg = await api('GET', '/auth/config');
    if (cfg.local_mode !== true || !cfg.ws_base) throw new Error('not in local mode: ' + JSON.stringify(cfg));
    r.ws_base = cfg.ws_base;
    step('local_mode');
    const sres = await fetch('/desktop/android-sdk', { headers: { Accept: 'application/json' } });
    const setup = await sres.json();
    if (!sres.ok || !['installed', 'needs_setup', 'unavailable', 'unsupported', 'installing'].includes(setup.state)) {
      throw new Error('android setup status: ' + sres.status + ' ' + JSON.stringify(setup).slice(0, 200));
    }
    step('android_setup_status', { state: setup.state, missing: setup.missing, licences: (setup.licenses || []).length });
    const ticket = (await api('POST', '/events/ticket', {})).ticket;
    await wsFirst(cfg.ws_base + '/api/v1/events?ticket=' + encodeURIComponent(ticket), false);
    step('events_websocket');
    await until('embedded worker online', async () => list(await api('GET', '/workers')).some((w) => w.status === 'online'));
    step('worker_online');
    // The desktop catalog only offers profiles for this computer's CPU; pair one with the mock image of that ABI.
    const profile = list(await api('GET', '/profiles')).find((p) => p.name === 'phone-mid');
    const image = list(await api('GET', '/images')).find((i) => i.engine === 'mock' && i.abi === profile.abi);
    const created = await api('POST', '/devices', { name: 'selftest-' + Date.now(), profile_id: profile.id, image_id: image.id, start: true });
    const dev = created.device;
    if (dev.engine !== 'mock') throw new Error('device engine is ' + dev.engine);
    await until('device running', async () => (await api('GET', '/devices/' + dev.id)).state === 'running');
    step('device_running', { engine: dev.engine });
    const app = list(await api('GET', '/apps')).find((a) => a.package_name === 'com.droidfleet.synthetic');
    await api('POST', '/devices/' + dev.id + '/apps', { app_id: app.id });
    await until('synthetic app installed', async () => list(await api('GET', '/devices/' + dev.id + '/apps')).some((a) => a.package_name === 'com.droidfleet.synthetic' && a.status === 'installed'));
    step('app_installed');
    const wf = list(await api('GET', '/workflows')).find((w) => w.name === 'Synthetic login and add items');
    const run = await api('POST', '/runs', { workflow_id: wf.id, target: { device_ids: [dev.id] }, inputs: { username: 'selftest' } });
    const final = await until('run finished', async () => { const x = await api('GET', '/runs/' + run.run_id); return ['succeeded', 'failed', 'cancelled'].includes(x.status) ? x : null; }, 120000);
    if (final.status !== 'succeeded') throw new Error('workflow run ' + final.status);
    step('workflow_succeeded');
    const sess = await api('POST', '/devices/' + dev.id + '/sessions', { mode: 'view' });
    const bytes = await wsFirst(cfg.ws_base + sess.ws_path, true);
    step('live_frame', { bytes });
    r.ok = true;
  } catch (e) {
    r.error = String((e && e.message) || e);
  }
  r.total_ms = Math.round(performance.now() - t0);
  window.go.main.App.SelfTestReport(JSON.stringify(r));
})();`
