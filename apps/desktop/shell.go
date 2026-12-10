package main

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/piyasak/androidservice/services/control-plane/localcore"
)

// shell is the asset-server handler of the window. While the core starts it serves a splash page that reloads
// itself; once the core is ready every request goes to the core's in-process UI handler.
type shell struct {
	mu        sync.RWMutex
	core      *localcore.Core
	err       error
	started   time.Time
	readyAt   time.Time
	readyOnce chan struct{}
}

func newShell() *shell { return &shell{started: time.Now(), readyOnce: make(chan struct{})} }

func (s *shell) start(ctx context.Context, opts localcore.Options) {
	c, err := localcore.Start(ctx, opts)
	s.mu.Lock()
	s.core, s.err, s.readyAt = c, err, time.Now()
	s.mu.Unlock()
	close(s.readyOnce)
	if err != nil {
		slog.Error("desktop core failed to start", "err", err)
		return
	}
	slog.Info("desktop core ready", "startup_ms", time.Since(s.started).Milliseconds(), "ws", c.WSAddr())
}

func (s *shell) state() (*localcore.Core, error, bool) {
	select {
	case <-s.readyOnce:
	default:
		return nil, nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.core, s.err, true
}

func (s *shell) close() {
	<-s.readyOnce
	s.mu.RLock()
	c := s.core
	s.mu.RUnlock()
	if c != nil {
		if err := c.Close(); err != nil {
			slog.Warn("desktop core shutdown", "err", err)
		}
	}
}

func (s *shell) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, err, done := s.state()
	if done && err == nil {
		c.UIHandler().ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'")
	data := map[string]any{"Starting": !done}
	if err != nil {
		data["Error"] = err.Error()
		data["LogDir"] = logDir
	}
	_ = splash.Execute(w, data)
}

// The splash reloads with a meta refresh (no inline script, so the CSP stays strict).
var splash = template.Must(template.New("splash").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>DroidFleet</title>
{{if .Starting}}<meta http-equiv="refresh" content="1">{{end}}
<style>
 body{font:14px system-ui,-apple-system,"Segoe UI",sans-serif;margin:0;display:grid;place-items:center;height:100vh;background:#0f172a;color:#e2e8f0}
 main{max-width:34rem;padding:2rem;text-align:center} h1{font-size:18px} p{color:#94a3b8} pre{white-space:pre-wrap;text-align:left;background:#1e293b;padding:1rem;border-radius:8px;color:#fca5a5}
</style></head>
<body><main id="df-splash">
{{if .Starting}}<h1>Starting DroidFleet…</h1>
<p>Preparing the local database. The first launch downloads PostgreSQL, which can take a minute.</p>
{{else}}<h1>DroidFleet could not start</h1>
<pre>{{.Error}}</pre><p>Logs: {{.LogDir}}</p>{{end}}
</main></body></html>`))
