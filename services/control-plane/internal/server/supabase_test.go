package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
)

// fakeSupabase stands in for Supabase Auth: it publishes a JWKS and answers GET /auth/v1/user.
type fakeSupabase struct {
	t     *testing.T
	srv   *httptest.Server
	key   *ecdsa.PrivateKey
	mu    sync.Mutex
	users map[string]map[string]any // bearer token -> /user response
	calls atomic.Int32              // /auth/v1/user requests
}

const fakeAnonKey = "sb_publishable_test"

func newFakeSupabase(t *testing.T) *fakeSupabase {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSupabase{t: t, key: k, users: map[string]map[string]any{}}
	x, y := make([]byte, 32), make([]byte, 32)
	k.X.FillBytes(x)
	k.Y.FillBytes(y)
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]any{{"kty": "EC", "crv": "P-256", "kid": "k1", "alg": "ES256",
		"x": base64.RawURLEncoding.EncodeToString(x), "y": base64.RawURLEncoding.EncodeToString(y)}}})
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/v1/.well-known/jwks.json":
			_, _ = w.Write(jwks)
		case "/auth/v1/user":
			f.calls.Add(1)
			if r.Header.Get("apikey") != fakeAnonKey {
				http.Error(w, `{"msg":"no apikey"}`, http.StatusUnauthorized)
				return
			}
			f.mu.Lock()
			u, ok := f.users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			f.mu.Unlock()
			if !ok {
				http.Error(w, `{"msg":"invalid token"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(u)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSupabase) configure(c *config.Config) {
	c.AuthMode = "supabase"
	c.SupabaseURL = f.srv.URL
	c.SupabasePublishableKey = fakeAnonKey
}

// session signs an access token for sub and registers what /auth/v1/user returns for it.
func (f *fakeSupabase) session(sub, email string, confirmed bool, mod func(user map[string]any)) string {
	f.t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"sub": sub, "email": email, "role": "authenticated", "aud": "authenticated", "iss": f.srv.URL + "/auth/v1",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
	})
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(f.key)
	if err != nil {
		f.t.Fatal(err)
	}
	u := map[string]any{"id": sub, "email": email, "email_confirmed_at": nil, "is_anonymous": false}
	if confirmed {
		u["email_confirmed_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	if mod != nil {
		mod(u)
	}
	f.mu.Lock()
	f.users[s] = u
	f.mu.Unlock()
	return s
}

func TestSupabaseInviteOnlyLinking(t *testing.T) {
	sb := newFakeSupabase(t)
	e := newEnv(t, sb.configure)
	const (
		ownerSub   = "00000000-0000-4000-8000-0000000000a1"
		inviteeSub = "00000000-0000-4000-8000-0000000000b2"
	)

	// Password login is off in supabase mode.
	if code, out := e.call("", "POST", "/api/v1/auth/login", map[string]string{"email": "owner@demo.local", "password": demoPW}); code != 400 {
		t.Fatalf("password login: %d %v", code, out)
	}

	// An account nobody invited gets nothing, however valid its token.
	e.tokens["stranger"] = sb.session("00000000-0000-4000-8000-0000000000c3", "stranger@example.com", true, nil)
	code, out := e.call("stranger", "GET", "/api/v1/me", nil)
	if code != 403 || errCode(out) != "not_invited" {
		t.Fatalf("uninvited: %d %v", code, out)
	}

	// The seeded owner signs in with a confirmed address that differs only in case: linked on first use.
	e.tokens["owner"] = sb.session(ownerSub, "Owner@Demo.Local", true, nil)
	me := e.req(200, "owner", "GET", "/api/v1/me", nil)
	if u := me["user"].(map[string]any); u["email"] != "owner@demo.local" {
		t.Fatalf("linked user: %v", u)
	}
	var ext string
	if err := e.db.Pool.QueryRow(context.Background(), `SELECT coalesce(external_id,'') FROM users WHERE email='owner@demo.local'`).Scan(&ext); err != nil || ext != ownerSub {
		t.Fatalf("external_id = %q, %v", ext, err)
	}
	calls := sb.calls.Load()
	e.req(200, "owner", "GET", "/api/v1/me", nil)
	if sb.calls.Load() != calls {
		t.Fatal("a linked user should be resolved by sub without asking Supabase again")
	}
	var linkEvents int
	e.sysQuery(`SELECT count(*) FROM audit_events WHERE action = 'auth.supabase_link' AND actor_type = 'user'`, &linkEvents)
	if linkEvents != 1 {
		t.Fatalf("link audit events = %d, want 1", linkEvents)
	}

	// The owner invites a new address.
	e.req(201, "owner", "POST", "/api/v1/users", map[string]string{"email": "new.operator@example.com", "role": "operator"})

	// An unconfirmed address cannot claim the invitation.
	e.tokens["unconfirmed"] = sb.session(inviteeSub, "new.operator@example.com", false, nil)
	if code, out := e.call("unconfirmed", "GET", "/api/v1/me", nil); code != 403 || errCode(out) != "email_unconfirmed" {
		t.Fatalf("unconfirmed: %d %v", code, out)
	}
	// Supabase must agree on who the token belongs to.
	e.tokens["mismatch"] = sb.session("00000000-0000-4000-8000-0000000000d4", "new.operator@example.com", true,
		func(u map[string]any) { u["id"] = "00000000-0000-4000-8000-0000000000ff" })
	if code, out := e.call("mismatch", "GET", "/api/v1/me", nil); code != 401 {
		t.Fatalf("sub mismatch: %d %v", code, out)
	}

	// Failed attempts are remembered: the same identity does not reach Supabase again for a while...
	calls = sb.calls.Load()
	e.tokens["confirmed"] = sb.session(inviteeSub, "new.operator@example.com", true, nil)
	if code, _ := e.call("confirmed", "GET", "/api/v1/me", nil); code != 403 || sb.calls.Load() != calls {
		t.Fatalf("throttle: code %d, supabase calls %d -> %d", code, calls, sb.calls.Load())
	}
	// ...and once the window has passed, the now-confirmed address links with the invited role.
	e.s.supabase.mu.Lock()
	e.s.supabase.clock = func() time.Time { return time.Now().Add(linkRetry + time.Second) }
	e.s.supabase.mu.Unlock()
	me = e.req(200, "confirmed", "GET", "/api/v1/me", nil)
	ms := me["memberships"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["role"] != "operator" {
		t.Fatalf("memberships: %v", ms)
	}

	// The invitation is used up: another Supabase account with the same address cannot take it over.
	e.tokens["second"] = sb.session("00000000-0000-4000-8000-0000000000e5", "new.operator@example.com", true, nil)
	if code, out := e.call("second", "GET", "/api/v1/me", nil); code != 403 || errCode(out) != "not_invited" {
		t.Fatalf("second claim: %d %v", code, out)
	}

	// A user whose memberships were all removed holds no invitation.
	e.req(201, "owner", "POST", "/api/v1/users", map[string]string{"email": "removed@example.com", "role": "viewer"})
	e.sysExec(`DELETE FROM memberships WHERE user_id = (SELECT id FROM users WHERE email = 'removed@example.com')`, 1)
	e.tokens["removed"] = sb.session("00000000-0000-4000-8000-0000000000a7", "removed@example.com", true, nil)
	if code, out := e.call("removed", "GET", "/api/v1/me", nil); code != 403 || errCode(out) != "not_invited" {
		t.Fatalf("no membership: %d %v", code, out)
	}

	// A disabled user cannot be linked.
	e.req(201, "owner", "POST", "/api/v1/users", map[string]string{"email": "gone@example.com", "role": "viewer"})
	e.sysExec(`UPDATE users SET disabled = true WHERE email = 'gone@example.com'`, 1)
	e.tokens["gone"] = sb.session("00000000-0000-4000-8000-0000000000f6", "gone@example.com", true, nil)
	if code, out := e.call("gone", "GET", "/api/v1/me", nil); code != 403 {
		t.Fatalf("disabled: %d %v", code, out)
	}
}

func (e *env) sysQuery(sql string, dst ...any) {
	e.t.Helper()
	if err := e.db.System(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), sql).Scan(dst...)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func TestSupabaseAuthConfigAndCSP(t *testing.T) {
	sb := newFakeSupabase(t)
	e := newEnv(t, sb.configure)
	cfg := e.req(200, "", "GET", "/api/v1/auth/config", nil)
	if cfg["mode"] != "supabase" || cfg["supabase_url"] != sb.srv.URL || cfg["supabase_publishable_key"] != fakeAnonKey {
		t.Fatalf("auth config: %v", cfg)
	}
	resp, err := http.Get(e.ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' ws: wss: "+sb.srv.URL+";") {
		t.Fatalf("CSP does not allow Supabase: %q", csp)
	}
}

func TestLocalAuthConfigHasNoSupabase(t *testing.T) {
	e := newEnv(t)
	cfg := e.req(200, "", "GET", "/api/v1/auth/config", nil)
	if _, ok := cfg["supabase_url"]; ok || cfg["mode"] != "local" {
		t.Fatalf("auth config: %v", cfg)
	}
}
