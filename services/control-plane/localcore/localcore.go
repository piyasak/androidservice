// Package localcore is the one-process core of DroidFleet Desktop (ADR 0006, phase 1).
//
// It runs, inside the calling process: an app-private embedded PostgreSQL, the control plane in local mode
// with the in-memory bus, and a worker agent (mock engine in phase 1) connected over an in-memory transport.
// The desktop shell talks to it through UIHandler, an http.Handler that is never bound to a TCP port.
// The only listener is a loopback WebSocket endpoint for live streams, guarded by Host, Origin and the
// existing single-use stream tickets.
package localcore

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/avd"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/services/control-plane/internal/bus"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
	"github.com/piyasak/androidservice/services/control-plane/internal/server"
	"github.com/piyasak/androidservice/services/worker/agent"
)

// DefaultWebviewOrigins are the Origin hosts of the Wails webview: "wails" (wails://wails on macOS and
// Linux) and "wails.localhost" (http://wails.localhost on Windows).
var DefaultWebviewOrigins = []string{"wails", "wails.localhost"}

// Options configure the core.
type Options struct {
	// DataDir holds the database, artifacts, worker state and local secrets. Required.
	DataDir string
	// DatabaseURL, when set, uses an existing PostgreSQL (as a NOSUPERUSER NOBYPASSRLS role) instead of the
	// embedded one. Used by tests; the desktop app leaves it empty.
	DatabaseURL string
	// WebFS serves the UI for non-API paths (SPA fallback to index.html). Optional.
	WebFS fs.FS
	// MockBootDelay simulates device boot time for the mock engine (default 300 ms).
	MockBootDelay time.Duration
	// WebviewOrigins are the Origin hosts accepted on the loopback WebSocket listener (default DefaultWebviewOrigins).
	WebviewOrigins []string
	// Logs receives embedded PostgreSQL output (default: DataDir/logs/postgres.log).
	Logs io.Writer
	// PGCacheDir holds the downloaded PostgreSQL archive (checksum-verified on download). Default: the
	// PGCacheEnv variable if set (CI and development share one download that way), else DataDir/postgres/cache.
	PGCacheDir string
	// AndroidSDKRoot is where the real Android engine (avd) finds the emulator and system images
	// (default avd.DefaultSDKRoot()). Without an SDK the engine reports why it is unavailable.
	AndroidSDKRoot string
	// AndroidRepoURL overrides Google's SDK repository for first-launch setup (tests only).
	AndroidRepoURL string
}

// PGCacheEnv names the environment variable that overrides the PostgreSQL archive cache directory.
const PGCacheEnv = "DROIDFLEET_PG_CACHE"

// Core is a running desktop core.
type Core struct {
	opts  Options
	pg    *embeddedPG
	db    *dbx.DB
	srv   *server.Server
	owner server.LocalOwner
	api   http.Handler

	avd   *avd.Adapter
	setup *androidSetup

	agentMu sync.Mutex
	agent   *agent.Agent // the embedded worker currently running
	runCtx  context.Context

	memLn  *memListener
	memSrv *http.Server
	wsLn   net.Listener
	wsSrv  *http.Server
	wsHost string

	tokMu  sync.Mutex
	tok    string
	tokExp time.Time

	cancel  context.CancelFunc
	agentWG sync.WaitGroup
	closeMu sync.Mutex
	closed  bool
	logFile *os.File
}

// Start brings up the core. On error everything already started is stopped again.
func Start(ctx context.Context, o Options) (c *Core, err error) {
	if o.DataDir == "" {
		return nil, errors.New("localcore: DataDir is required")
	}
	if o.MockBootDelay <= 0 {
		o.MockBootDelay = 300 * time.Millisecond
	}
	if len(o.WebviewOrigins) == 0 {
		o.WebviewOrigins = DefaultWebviewOrigins
	}
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return nil, err
	}
	c = &Core{opts: o}
	defer func() {
		if err != nil {
			_ = c.Close()
			c = nil
		}
	}()
	if c.opts.Logs == nil {
		if err := os.MkdirAll(filepath.Join(o.DataDir, "logs"), 0o700); err != nil {
			return c, err
		}
		f, err := os.OpenFile(filepath.Join(o.DataDir, "logs", "postgres.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return c, err
		}
		c.logFile, c.opts.Logs = f, f
	}
	sec, err := loadOrCreateSecrets(o.DataDir)
	if err != nil {
		return c, err
	}
	dbURL := o.DatabaseURL
	if dbURL == "" {
		if err := checkNotRoot(); err != nil {
			return c, err
		}
		if err := tieChildrenToProcess(); err != nil {
			// Not fatal: the next launch still stops a server left behind (stopStale).
			slog.Warn("PostgreSQL will outlive the app if it is killed", "err", err)
		}
		cacheDir := o.PGCacheDir
		if cacheDir == "" {
			cacheDir = os.Getenv(PGCacheEnv)
		}
		c.pg, err = startPG(ctx, o.DataDir, cacheDir, sec, c.opts.Logs)
		if err != nil {
			return c, err
		}
		dbURL = c.pg.appURL
	}
	c.db, err = dbx.Open(ctx, dbURL)
	if err != nil {
		return c, err
	}
	if _, err := c.db.Migrate(ctx); err != nil {
		return c, fmt.Errorf("migrate: %w", err)
	}

	// Loopback WebSocket listener: bound before the server is configured so its address is known.
	c.wsLn, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return c, err
	}
	c.wsHost = c.wsLn.Addr().String()

	key, _ := base64.StdEncoding.DecodeString(sec.SecretsKey)
	jwt := []byte(sec.JWTSecret)
	cfg := &config.Config{
		ListenAddr: "", PublicURL: "http://" + c.wsHost, DatabaseURL: dbURL, NATSURL: "memory",
		JWTSecret: jwt, TicketSecret: config.Derive(jwt, "ticket"), ArtifactSecret: config.Derive(jwt, "artifact"), SecretsKey: key,
		ArtifactDir: filepath.Join(o.DataDir, "artifacts"), AuthMode: "local", EntitlementKeys: map[string]string{},
		HeartbeatTimeout: 30 * time.Second, OperationLease: 60 * time.Second, ReconcileEvery: 2 * time.Second,
		LocalMode: true, WSBase: "ws://" + c.wsHost, WSOriginHosts: o.WebviewOrigins,
	}
	c.srv, err = server.New(cfg, c.db, bus.NewMemory())
	if err != nil {
		return c, err
	}
	c.owner, err = c.srv.BootstrapLocal(ctx)
	if err != nil {
		return c, fmt.Errorf("bootstrap local owner: %w", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	c.cancel, c.runCtx = cancel, runCtx
	if err := c.srv.Start(runCtx); err != nil {
		return c, err
	}
	c.api = c.srv.Handler()

	c.wsSrv = &http.Server{Handler: c.wsGuard(c.api), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = c.wsSrv.Serve(c.wsLn) }()

	c.memLn = newMemListener()
	c.memSrv = &http.Server{Handler: c.api, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = c.memSrv.Serve(c.memLn) }()

	if err := c.startWorker(ctx, runCtx); err != nil {
		return c, err
	}
	c.setup = c.newSetup()
	return c, nil
}

// startWorker enrolls (or reuses the stored credential of) the embedded worker and runs it.
func (c *Core) startWorker(ctx, runCtx context.Context) error {
	dir := filepath.Join(c.opts.DataDir, "worker")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	credFile := filepath.Join(dir, "credential.json")
	hc := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DialContext: c.memLn.DialContext, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second}}
	mk := func() (*agent.Agent, error) {
		tok, err := c.srv.CreateEnrollmentToken(ctx, c.owner.TenantID, "this-computer", 10*time.Minute)
		if err != nil {
			return nil, err
		}
		m := mock.New(mock.Options{BootDelay: c.opts.MockBootDelay, StatePath: filepath.Join(dir, "mock-state.json"), MaxDevices: 50})
		if c.avd == nil {
			c.avd = avd.New(avd.Options{SDKRoot: c.opts.AndroidSDKRoot, DataDir: filepath.Join(dir, "avd")})
		}
		a := agent.New(agent.Config{ControlPlane: "http://localcore", Name: "this-computer", EnrollToken: tok,
			CredentialFile: credFile, DataDir: dir, Concurrency: 4, HeartbeatEvery: 5 * time.Second, HTTPClient: hc,
			Labels: map[string]string{"mode": "desktop"}},
			map[string]adapters.Runtime{adapters.EngineMock: m, adapters.EngineAVD: c.avd}, 16384)
		return a, a.Enroll(ctx)
	}
	a, err := mk()
	if err != nil {
		// A stored credential that the server no longer accepts is replaced by a fresh enrollment.
		_ = os.Remove(credFile)
		if a, err = mk(); err != nil {
			return fmt.Errorf("enroll embedded worker: %w", err)
		}
	}
	c.setAgent(a)
	c.agentWG.Add(1)
	go func() {
		defer c.agentWG.Done()
		for runCtx.Err() == nil {
			err := a.Run(runCtx)
			if runCtx.Err() != nil {
				return
			}
			slog.Warn("embedded worker stopped; restarting", "err", err)
			if errors.Is(err, agent.ErrUnauthorized) {
				_ = os.Remove(credFile)
				if na, e := mk(); e == nil {
					a = na
					c.setAgent(a)
				}
			}
			select {
			case <-runCtx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	return nil
}

func (c *Core) setAgent(a *agent.Agent) {
	c.agentMu.Lock()
	c.agent = a
	c.agentMu.Unlock()
}

// Owner is the local owner (tenant and user ids).
func (c *Core) Owner() server.LocalOwner { return c.owner }

// WSAddr is the loopback address of the WebSocket listener.
func (c *Core) WSAddr() string { return c.wsHost }

// token returns a valid access token for the owner, minting a new one shortly before expiry.
func (c *Core) token() (string, error) {
	c.tokMu.Lock()
	defer c.tokMu.Unlock()
	if c.tok != "" && time.Until(c.tokExp) > 2*time.Minute {
		return c.tok, nil
	}
	t, exp, err := c.srv.IssueAccessToken(c.owner.UserID, c.owner.Email)
	if err != nil {
		return "", err
	}
	c.tok, c.tokExp = t, exp
	return t, nil
}

// UIHandler serves the desktop UI and its API in-process. It is meant for the webview's asset server only and
// must never be bound to a network listener: every API request it serves is authenticated as the owner.
func (c *Core) UIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/desktop/android-sdk"):
			if c.setup == nil {
				http.Error(w, "starting", http.StatusServiceUnavailable)
				return
			}
			c.serveSetup(w, r)
			return
		case strings.HasPrefix(p, "/api/v1/worker/"), p == "/metrics":
			http.NotFound(w, r) // worker protocol and metrics are not part of the UI surface
			return
		case strings.HasPrefix(p, "/api/"), p == "/healthz", p == "/readyz":
			tok, err := c.token()
			if err != nil {
				http.Error(w, "session unavailable", http.StatusServiceUnavailable)
				return
			}
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+tok)
			c.api.ServeHTTP(w, r)
			return
		}
		c.serveWeb(w, r)
	})
}

func (c *Core) serveWeb(w http.ResponseWriter, r *http.Request) {
	if c.opts.WebFS == nil {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if st, err := fs.Stat(c.opts.WebFS, name); err != nil || st.IsDir() {
		name = "index.html" // SPA fallback
		w.Header().Set("Cache-Control", "no-cache")
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	// connect-src allows the in-process API ('self') and exactly the loopback WebSocket listener.
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; connect-src 'self' ws://"+c.wsHost+
		"; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	http.ServeFileFS(w, r, c.opts.WebFS, name)
}

// wsGuard restricts the loopback listener to the two WebSocket endpoints, from the webview only.
func (c *Core) wsGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/stream" && r.URL.Path != "/api/v1/events" {
			http.NotFound(w, r)
			return
		}
		// Host check defeats DNS rebinding; Origin check defeats other local web pages (CSRF to localhost).
		if r.Host != c.wsHost {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		u, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || u.Host == "" || !contains(c.opts.WebviewOrigins, u.Host) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Close stops the worker, the control plane, the listeners and the embedded database, in that order.
func (c *Core) Close() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	if c.setup != nil {
		c.setup.stop()
		c.setup.wait()
	}
	c.agentWG.Wait()
	if c.avd != nil {
		// Emulators are separate processes: stop them (saving their quick-boot snapshots) before exiting.
		stCtx, stDone := context.WithTimeout(context.Background(), 90*time.Second)
		c.avd.StopAll(stCtx)
		stDone()
	}
	shCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if c.memSrv != nil {
		_ = c.memSrv.Shutdown(shCtx)
	}
	if c.memLn != nil {
		_ = c.memLn.Close()
	}
	if c.wsSrv != nil {
		_ = c.wsSrv.Shutdown(shCtx)
	} else if c.wsLn != nil {
		_ = c.wsLn.Close()
	}
	if c.srv != nil {
		c.srv.Shutdown()
	}
	if c.db != nil {
		c.db.Close()
	}
	var err error
	if c.pg != nil {
		err = c.pg.stop()
	}
	if c.logFile != nil {
		_ = c.logFile.Close()
	}
	return err
}
