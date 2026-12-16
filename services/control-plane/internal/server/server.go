// Package server implements the DroidFleet control plane: REST API, worker protocol, gateway and loops.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/artifacts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
	"github.com/piyasak/androidservice/services/control-plane/internal/bus"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
	"github.com/piyasak/androidservice/services/control-plane/internal/entitlement"
	"github.com/piyasak/androidservice/services/control-plane/internal/secrets"
)

// Version of the control plane.
const Version = "0.5.0"

// Server is the control plane.
type Server struct {
	logins   *loginLimiter
	cfg      *config.Config
	db       *dbx.DB
	bus      bus.Bus
	issuer   *auth.Issuer
	supabase *supabaseLinker // AUTH_MODE=supabase only
	csp      string          // Content-Security-Policy for the web UI
	box      *secrets.Box
	store    artifacts.Store
	verifier *entitlement.Verifier
	metrics  *metrics
	http     *http.Client // for approved integrations (SSRF-guarded)

	waitMu  sync.Mutex
	waiters map[string]chan struct{}

	streamMu sync.Mutex
	streams  int

	stop context.CancelFunc
	wg   sync.WaitGroup
	now  func() time.Time
}

// New wires dependencies.
func New(cfg *config.Config, db *dbx.DB, b bus.Bus) (*Server, error) {
	box, err := secrets.New(cfg.SecretsKey)
	if err != nil {
		return nil, err
	}
	v, err := entitlement.NewVerifier(cfg.EntitlementKeys)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.ArtifactDir, 0o750); err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, db: db, bus: b, box: box, verifier: v,
		issuer:  &auth.Issuer{Secret: cfg.JWTSecret, TTL: 15 * time.Minute, Supabase: supabaseVerifier(cfg)},
		store:   &artifacts.FS{Dir: cfg.ArtifactDir},
		metrics: newMetrics(),
		waiters: map[string]chan struct{}{},
		now:     time.Now,
		logins:  newLoginLimiter(),
	}
	s.supabase = newSupabaseLinker(cfg)
	connect := "'self' ws: wss:"
	if s.supabase != nil {
		connect += " " + cfg.SupabaseURL // the sign-in page talks to Supabase Auth directly
	}
	s.csp = "default-src 'self'; img-src 'self' blob: data:; connect-src " + connect + "; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'"
	s.http = guardedClient(cfg.AllowPrivateHTTP)
	return s, nil
}

// Start launches background loops (outbox relay, reconciler, scheduler, job wake-ups).
func (s *Server) Start(ctx context.Context) error {
	if err := s.backfillPresetPeripherals(ctx); err != nil {
		return fmt.Errorf("preset peripherals: %w", err)
	}
	ctx, s.stop = context.WithCancel(ctx)
	unsub, err := s.bus.SubscribeDurable(ctx, "df.jobs.>", func(b []byte) {
		var m struct {
			WorkerID string `json:"worker_id"`
		}
		if json.Unmarshal(b, &m) == nil {
			s.wake(m.WorkerID)
		}
	})
	if err != nil {
		return err
	}
	s.loop(ctx, "outbox", 200*time.Millisecond, s.relayOutbox)
	s.loop(ctx, "reconcile", s.cfg.ReconcileEvery, s.reconcile)
	s.loop(ctx, "dispatch", 500*time.Millisecond, s.dispatchRuns)
	s.loop(ctx, "scheduler", 2*time.Second, s.runScheduler)
	s.loop(ctx, "usage", time.Minute, s.recordUsage)
	s.loop(ctx, "retention", time.Hour, s.enforceRetention)
	go func() { <-ctx.Done(); unsub() }()
	return nil
}

func (s *Server) loop(ctx context.Context, name string, every time.Duration, fn func(context.Context) error) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("background loop error", "loop", name, "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// Shutdown stops loops.
func (s *Server) Shutdown() {
	if s.stop != nil {
		s.stop()
	}
	s.wg.Wait()
}

func (s *Server) wake(workerID string) {
	s.waitMu.Lock()
	ch := s.waiters[workerID]
	s.waitMu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Server) waiter(workerID string) (chan struct{}, func()) {
	s.waitMu.Lock()
	defer s.waitMu.Unlock()
	ch := s.waiters[workerID]
	if ch == nil {
		ch = make(chan struct{}, 1)
		s.waiters[workerID] = ch
	}
	return ch, func() {}
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.requestIDMW, s.recoverMW, s.securityHeadersMW, s.corsMW, s.metricsMW)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ok", "version": Version})
	})
	r.Get("/readyz", s.readyz)
	r.Handle("/metrics", s.metricsHandler())
	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/auth/login", s.login)
		r.Get("/auth/config", s.authConfig)
		r.Get("/me", s.route("", s.me))
		r.Get("/artifacts/{id}/content", s.artifactContent)
		r.Get("/stream", s.streamWS)
		r.Get("/events", s.eventsWS)
		s.workerRoutes(r)
		s.tenantRoutes(r)
	})
	if s.cfg.WebDir != "" {
		r.NotFound(s.spa)
	}
	return r
}

func (s *Server) tenantRoutes(r chi.Router) {
	// Workers (admin) — the worker protocol itself lives in workerRoutes.
	r.Get("/workers", s.route(auth.PermRead, s.listWorkers))
	r.Get("/workers/{id}", s.route(auth.PermRead, s.getWorker))
	r.Post("/workers/enrollment-tokens", s.route(auth.PermWorkerManage, s.createEnrollmentToken))
	r.Post("/workers/{id}/drain", s.route(auth.PermWorkerManage, s.drainWorker))
	r.Post("/workers/{id}/revoke", s.route(auth.PermWorkerManage, s.revokeWorker))
	r.Get("/capabilities", s.route(auth.PermRead, s.capabilities))
	// Catalog.
	r.Get("/hardware-presets", s.route(auth.PermRead, s.listHardwarePresets))
	r.Get("/profiles", s.route(auth.PermRead, s.listProfiles))
	r.Post("/profiles", s.route(auth.PermCatalogManage, s.createProfile))
	r.Patch("/profiles/{id}", s.route(auth.PermCatalogManage, s.updateProfile))
	r.Delete("/profiles/{id}", s.route(auth.PermCatalogManage, s.deleteProfile))
	r.Post("/profiles/{id}/default", s.route(auth.PermCatalogManage, s.setDefaultProfile))
	r.Post("/profiles/{id}/reset", s.route(auth.PermCatalogManage, s.resetProfile))
	r.Get("/images", s.route(auth.PermRead, s.listImages))
	r.Post("/images", s.route(auth.PermCatalogManage, s.createImage))
	r.Post("/images/{id}/approve", s.route(auth.PermCatalogManage, s.approveImage))
	r.Delete("/images/{id}", s.route(auth.PermCatalogManage, s.deleteImage))
	r.Get("/apps", s.route(auth.PermRead, s.listApps))
	r.Post("/apps", s.route(auth.PermCatalogManage, s.uploadApp))
	r.Post("/apps/{id}/approve", s.route(auth.PermCatalogManage, s.approveApp))
	r.Delete("/apps/{id}", s.route(auth.PermCatalogManage, s.deleteApp))
	r.Get("/integrations", s.route(auth.PermRead, s.listIntegrations))
	r.Post("/integrations", s.route(auth.PermCatalogManage, s.createIntegration))
	r.Delete("/integrations/{id}", s.route(auth.PermCatalogManage, s.deleteIntegration))
	r.Get("/secrets", s.route(auth.PermRead, s.listSecrets))
	r.Post("/secrets", s.route(auth.PermSecretManage, s.putSecret))
	r.Delete("/secrets/{id}", s.route(auth.PermSecretManage, s.deleteSecret))
	// Devices.
	r.Get("/devices", s.route(auth.PermRead, s.listDevices))
	r.Post("/devices", s.route(auth.PermDeviceManage, s.createDevice))
	r.Post("/devices/clone", s.route(auth.PermDeviceManage, s.cloneDevice))
	r.Get("/devices/{id}", s.route(auth.PermRead, s.getDevice))
	r.Patch("/devices/{id}", s.route(auth.PermDeviceManage, s.patchDevice))
	r.Delete("/devices/{id}", s.route(auth.PermDeviceManage, s.deleteDevice))
	r.Post("/devices/{id}/actions", s.route(auth.PermDeviceOperate, s.deviceAction))
	r.Post("/devices/{id}/conditions", s.route(auth.PermDeviceOperate, s.setDeviceConditions))
	r.Post("/devices/{id}/sessions", s.route(auth.PermDeviceView, s.createSession))
	r.Get("/devices/{id}/apps", s.route(auth.PermRead, s.listDeviceApps))
	r.Post("/devices/{id}/apps", s.route(auth.PermDeviceOperate, s.installApp))
	r.Post("/devices/{id}/apps/{app_id}/{action}", s.route(auth.PermDeviceOperate, s.appAction))
	r.Post("/devices/{id}/snapshots", s.route(auth.PermDeviceManage, s.snapshotDevice))
	r.Post("/devices/{id}/ai/propose", s.route(auth.PermAIPropose, s.aiPropose))
	r.Get("/snapshots", s.route(auth.PermRead, s.listSnapshots))
	r.Get("/operations", s.route(auth.PermRead, s.listOperations))
	r.Get("/operations/{id}", s.route(auth.PermRead, s.getOperation))
	r.Get("/ai/proposals", s.route(auth.PermRead, s.listProposals))
	r.Post("/ai/proposals/{id}/{decision}", s.route(auth.PermAIPropose, s.decideProposal))
	// Workflows and runs.
	r.Get("/workflows", s.route(auth.PermRead, s.listWorkflows))
	r.Post("/workflows", s.route(auth.PermWorkflowEdit, s.createWorkflow))
	r.Post("/workflows/validate", s.route(auth.PermRead, s.validateWorkflow))
	r.Get("/workflows/node-types", s.route(auth.PermRead, s.nodeTypes))
	r.Post("/workflows/from-recording", s.route(auth.PermWorkflowEdit, s.workflowFromRecording))
	r.Get("/workflows/{id}", s.route(auth.PermRead, s.getWorkflow))
	r.Put("/workflows/{id}/draft", s.route(auth.PermWorkflowEdit, s.saveDraft))
	r.Get("/workflows/{id}/versions/{version}", s.route(auth.PermRead, s.getWorkflowVersion))
	r.Post("/workflows/{id}/versions/{version}/publish", s.route(auth.PermWorkflowEdit, s.publishVersion))
	r.Delete("/workflows/{id}", s.route(auth.PermWorkflowEdit, s.archiveWorkflow))
	r.Get("/runs", s.route(auth.PermRead, s.listRuns))
	r.Post("/runs", s.route(auth.PermRunExecute, s.createRun))
	r.Get("/runs/{id}", s.route(auth.PermRead, s.getRun))
	r.Post("/runs/{id}/cancel", s.route(auth.PermRunExecute, s.cancelRun))
	r.Post("/runs/{id}/retry", s.route(auth.PermRunExecute, s.retryRun))
	r.Post("/runs/{id}/steps/{step_id}/{decision}", s.route(auth.PermRunExecute, s.decideStep))
	r.Get("/schedules", s.route(auth.PermRead, s.listSchedules))
	r.Post("/schedules", s.route(auth.PermWorkflowEdit, s.createSchedule))
	r.Patch("/schedules/{id}", s.route(auth.PermWorkflowEdit, s.patchSchedule))
	r.Delete("/schedules/{id}", s.route(auth.PermWorkflowEdit, s.deleteSchedule))
	r.Post("/artifacts/{id}/url", s.route(auth.PermRead, s.artifactURL))
	// Observability, governance.
	r.Get("/metrics/summary", s.route(auth.PermRead, s.metricsSummary))
	r.Get("/alerts", s.route(auth.PermRead, s.listAlerts))
	r.Post("/alerts/{id}/{action}", s.route(auth.PermAlertManage, s.alertAction))
	r.Get("/audit", s.route(auth.PermAuditRead, s.listAudit))
	r.Get("/usage", s.route(auth.PermRead, s.usage))
	r.Get("/entitlements", s.route(auth.PermRead, s.getEntitlements))
	r.Post("/entitlements", s.route(auth.PermBillingManage, s.uploadEntitlement))
	r.Get("/users", s.route(auth.PermRead, s.listUsers))
	r.Post("/users", s.route(auth.PermUserManage, s.addUser))
	r.Patch("/users/{id}", s.route(auth.PermUserManage, s.patchUser))
	r.Delete("/users/{id}", s.route(auth.PermUserManage, s.removeUser))
	r.Get("/settings", s.route(auth.PermRead, s.getSettings))
	r.Put("/settings", s.route(auth.PermBillingManage, s.putSettings))
	r.Post("/events/ticket", s.route(auth.PermRead, s.eventsTicket))
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status := map[string]any{"database": "ok", "bus": "ok"}
	code := 200
	if err := s.db.Pool.Ping(ctx); err != nil {
		status["database"], code = "unavailable", 503
	}
	if !s.bus.Healthy() {
		status["bus"], code = "unavailable", 503
	}
	writeJSON(w, code, status)
}

func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, r, errNotFound)
		return
	}
	p := filepath.Join(s.cfg.WebDir, filepath.Clean("/"+r.URL.Path))
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFile(w, r, p)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(s.cfg.WebDir, "index.html"))
}

// ---- middleware ----

func (s *Server) requestIDMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 64 {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyRequestID, id)))
	})
}

func (s *Server) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "request_id", requestID(r.Context()), "panic", v)
				writeErr(w, r, errf(500, "internal", "internal error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeadersMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Content-Security-Policy", s.csp)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		for _, o := range s.cfg.CORSOrigins {
			if o == origin {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Tenant-ID, X-Request-ID")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---- request context for authenticated tenant routes ----

// User is the authenticated principal.
type User struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

type rc struct {
	w        http.ResponseWriter
	r        *http.Request
	ctx      context.Context
	user     User
	tenantID string
	role     string
	reqID    string
}

func (c *rc) param(k string) string { return chi.URLParam(c.r, k) }

func (c *rc) uuidParam(k string) (string, error) {
	v := chi.URLParam(c.r, k)
	if !isUUID(v) {
		return "", errNotFound
	}
	return v, nil
}

func (c *rc) json(status int, v any) error { writeJSON(c.w, status, v); return nil }

type handler func(*rc) error

// authenticate resolves the bearer token to a user.
func (s *Server) authenticate(r *http.Request) (User, error) {
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || tok == "" {
		return User{}, errUnauthorized
	}
	claims, supa, err := s.issuer.Verify(r.Context(), tok)
	if err != nil {
		return User{}, errUnauthorized
	}
	var u User
	var disabled bool
	q := `SELECT id::text, email, display_name, disabled FROM users WHERE id::text = $1`
	if supa {
		q = `SELECT id::text, email, display_name, disabled FROM users WHERE external_id = $1`
	}
	err = s.db.Pool.QueryRow(r.Context(), q, claims.UserID).Scan(&u.ID, &u.Email, &u.DisplayName, &disabled)
	if supa && errors.Is(err, pgx.ErrNoRows) {
		return s.linkSupabase(r.Context(), tok, claims)
	}
	if err != nil || disabled {
		return User{}, errUnauthorized
	}
	return u, nil
}

// route wraps a handler with authentication, tenant membership resolution and a permission check.
// perm == "" means authentication only (no tenant required).
func (s *Server) route(perm string, fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.authenticate(r)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		c := &rc{w: w, r: r, ctx: r.Context(), user: u, reqID: requestID(r.Context())}
		if perm != "" {
			tid := r.Header.Get("X-Tenant-ID")
			if tid != "" && !isUUID(tid) {
				writeErr(w, r, forbidden("not a member of this tenant"))
				return
			}
			// The tenant id from the client is never trusted without a membership lookup.
			err := s.db.System(r.Context(), func(tx pgx.Tx) error {
				if tid == "" {
					return tx.QueryRow(r.Context(), `SELECT tenant_id::text, role FROM memberships WHERE user_id=$1 ORDER BY created_at LIMIT 1`, u.ID).Scan(&c.tenantID, &c.role)
				}
				return tx.QueryRow(r.Context(), `SELECT tenant_id::text, role FROM memberships WHERE user_id=$1 AND tenant_id=$2`, u.ID, tid).Scan(&c.tenantID, &c.role)
			})
			if err != nil {
				if tid != "" {
					s.auditDenied(r.Context(), tid, u.ID, "tenant.access", r.URL.Path, c.reqID)
				}
				writeErr(w, r, forbidden("not a member of this tenant"))
				return
			}
			if !auth.Can(c.role, perm) {
				s.auditDenied(r.Context(), c.tenantID, u.ID, "permission."+perm, r.Method+" "+r.URL.Path, c.reqID)
				writeErr(w, r, forbidden("role "+c.role+" lacks permission "+perm))
				return
			}
		}
		if err := s.withIdempotency(c, fn); err != nil {
			writeErr(w, r, err)
		}
	}
}

// tx runs fn in a tenant-scoped transaction (RLS applies).
func (c *rc) tx(s *Server, fn func(pgx.Tx) error) error { return s.db.Tenant(c.ctx, c.tenantID, fn) }

// ---- audit ----

func redactMeta(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || lk == "value" {
			out[k] = "[redacted]"
			continue
		}
		out[k] = v
	}
	return out
}

func (s *Server) audit(ctx context.Context, tx pgx.Tx, tenantID, actorType, actorID, action, targetType, targetID, outcome, reqID string, meta map[string]any) error {
	b, _ := json.Marshal(redactMeta(meta))
	_, err := tx.Exec(ctx, `INSERT INTO audit_events(tenant_id, actor_type, actor_id, action, target_type, target_id, outcome, request_id, metadata)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, tenantID, actorType, actorID, action, targetType, targetID, outcome, reqID, b)
	return err
}

func (c *rc) audit(s *Server, tx pgx.Tx, action, targetType, targetID string, meta map[string]any) error {
	return s.audit(c.ctx, tx, c.tenantID, "user", c.user.ID, action, targetType, targetID, "success", c.reqID, meta)
}

func (s *Server) auditDenied(ctx context.Context, tenantID, userID, action, target, reqID string) {
	if !isUUID(tenantID) {
		return
	}
	_ = s.db.System(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE id=$1)`, tenantID).Scan(&exists); err != nil || !exists {
			return err
		}
		return s.audit(ctx, tx, tenantID, "user", userID, action, "request", target, "denied", reqID, nil)
	})
}

// publishEvent sends a best-effort UI event to the tenant's event stream.
func (s *Server) publishEvent(tenantID, typ, id string, data any) {
	b, _ := json.Marshal(map[string]any{"type": typ, "id": id, "data": data, "ts": time.Now().UTC()})
	_ = s.bus.Publish("df.events."+tenantID, b)
}

func hashBody(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
