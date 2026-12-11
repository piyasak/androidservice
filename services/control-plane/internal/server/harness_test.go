package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/services/control-plane/internal/bus"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
	"github.com/piyasak/androidservice/services/worker/agent"
)

const demoPW = "demo-password-123"

type env struct {
	t      *testing.T
	s      *Server
	ts     *httptest.Server
	db     *dbx.DB
	priv   ed25519.PrivateKey
	tokens map[string]string
	tenant map[string]string
}

func newEnv(t *testing.T, opts ...func(*config.Config)) *env {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set (integration tests need PostgreSQL; see README)")
	}
	ctx := context.Background()
	db, err := dbx.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `DROP SEQUENCE IF EXISTS fencing_seq`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cfg := &config.Config{
		ListenAddr: ":0", DatabaseURL: url, NATSURL: "memory", JWTSecret: []byte("integration-test-secret-0123456789abcdef"),
		SecretsKey: key, ArtifactDir: t.TempDir(), AuthMode: "local", SeedDemo: true, DemoPassword: demoPW,
		EntitlementKeys:  map[string]string{"test": base64.StdEncoding.EncodeToString(pub)},
		HeartbeatTimeout: 2 * time.Second, OperationLease: 4 * time.Second, ReconcileEvery: 250 * time.Millisecond,
	}
	cfg.TicketSecret = append([]byte("t"), cfg.JWTSecret...)
	cfg.ArtifactSecret = append([]byte("a"), cfg.JWTSecret...)
	for _, o := range opts {
		o(cfg)
	}
	s, err := New(cfg, db, bus.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	if err := s.Start(sctx); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	cfg.PublicURL = ts.URL
	e := &env{t: t, s: s, ts: ts, db: db, priv: priv, tokens: map[string]string{}, tenant: map[string]string{}}
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close(); cancel(); s.Shutdown(); db.Close() })
	return e
}

// call performs an API request as a demo user; tenant "" uses the user's default membership.
func (e *env) call(user, method, path string, body any, hdr ...string) (int, map[string]any) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.login(user))
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	b, _ := io.ReadAll(resp.Body)
	if len(b) > 0 && b[0] == '{' {
		_ = json.Unmarshal(b, &out)
	} else if len(b) > 0 && b[0] == '[' {
		var arr []any
		_ = json.Unmarshal(b, &arr)
		out["items"] = arr
	}
	return resp.StatusCode, out
}

func (e *env) login(email string) string {
	if t, ok := e.tokens[email]; ok {
		return t
	}
	b, _ := json.Marshal(map[string]string{"email": email, "password": demoPW})
	resp, err := http.Post(e.ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.AccessToken == "" {
		e.t.Fatalf("login failed for %s: %d", email, resp.StatusCode)
	}
	e.tokens[email] = out.AccessToken
	return out.AccessToken
}

func (e *env) must(code int, want int, out map[string]any) map[string]any {
	e.t.Helper()
	if code != want {
		e.t.Fatalf("expected HTTP %d, got %d: %v", want, code, out)
	}
	return out
}

func eventually(t *testing.T, timeout time.Duration, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// startWorker enrolls a worker in the tenant of `admin` and runs it with the mock adapter.
func (e *env) startWorker(admin, name string, m *mock.Adapter) (context.CancelFunc, string) {
	e.t.Helper()
	code, out := e.call(admin, "POST", "/api/v1/workers/enrollment-tokens", map[string]any{"name": name})
	e.must(code, 201, out)
	return e.startWorkerWithToken(name, out["token"].(string), m)
}

func (e *env) startWorkerWithToken(name, token string, m *mock.Adapter) (context.CancelFunc, string) {
	e.t.Helper()
	dir := e.t.TempDir()
	if m == nil {
		m = mock.New(mock.Options{BootDelay: 30 * time.Millisecond})
	}
	a := agent.New(agent.Config{ControlPlane: e.ts.URL, Name: name, EnrollToken: token, CredentialFile: filepath.Join(dir, "cred.json"), DataDir: dir,
		HeartbeatEvery: 300 * time.Millisecond, Concurrency: 4}, map[string]adapters.Runtime{"mock": m}, 65536)
	ctx, cancel := context.WithCancel(context.Background())
	if err := a.Enroll(ctx); err != nil {
		e.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = a.Run(ctx); close(done) }()
	var cred struct {
		WorkerID string `json:"worker_id"`
	}
	b, _ := os.ReadFile(filepath.Join(dir, "cred.json"))
	_ = json.Unmarshal(b, &cred)
	stop := func() { cancel(); <-done }
	e.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	return stop, cred.WorkerID
}

func (e *env) catalog(user string) (profile, image string) {
	_, p := e.call(user, "GET", "/api/v1/profiles", nil)
	for _, it := range p["items"].([]any) {
		m := it.(map[string]any)
		if m["name"] == "phone-small" {
			profile = m["id"].(string)
		}
	}
	_, i := e.call(user, "GET", "/api/v1/images", nil)
	for _, it := range i["items"].([]any) {
		m := it.(map[string]any)
		if m["name"] == "mock-android-14-x86_64" {
			image = m["id"].(string)
		}
	}
	return
}

func (e *env) createDevice(user, name string, start bool, labels map[string]string) string {
	e.t.Helper()
	p, i := e.catalog(user)
	code, out := e.call(user, "POST", "/api/v1/devices", map[string]any{"name": name, "profile_id": p, "image_id": i, "start": start, "labels": labels})
	e.must(code, 202, out)
	return out["device"].(map[string]any)["id"].(string)
}

func (e *env) createDeviceExpect(user, name string, start bool, labels map[string]string, want int) map[string]any {
	p, i := e.catalog(user)
	code, out := e.call(user, "POST", "/api/v1/devices", map[string]any{"name": name, "profile_id": p, "image_id": i, "start": start, "labels": labels})
	return e.must(code, want, out)
}

func (e *env) deviceState(user, id string) string {
	_, d := e.call(user, "GET", "/api/v1/devices/"+id, nil)
	s, _ := d["state"].(string)
	return s
}

func (e *env) waitState(user, id, state string) {
	e.t.Helper()
	eventually(e.t, 10*time.Second, "device "+id+" to be "+state, func() bool { return e.deviceState(user, id) == state })
}

// req performs a call and asserts the status code.
func (e *env) req(want int, user, method, path string, body any, hdr ...string) map[string]any {
	e.t.Helper()
	code, out := e.call(user, method, path, body, hdr...)
	if code != want {
		e.t.Fatalf("%s %s as %s: expected HTTP %d, got %d: %v", method, path, user, want, code, out)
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

// sysExec runs SQL as the system (RLS bypass flag) and asserts the affected row count (-1 = any).
func (e *env) sysExec(sql string, wantRows int64, args ...any) {
	e.t.Helper()
	err := e.db.System(context.Background(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(context.Background(), sql, args...)
		if err != nil {
			return err
		}
		if wantRows >= 0 && tag.RowsAffected() != wantRows {
			e.t.Fatalf("%s: affected %d rows, want %d", sql, tag.RowsAffected(), wantRows)
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

type pgxTx = pgx.Tx
