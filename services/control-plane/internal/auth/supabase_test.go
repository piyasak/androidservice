package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testIss = "https://example-ref.supabase.co/auth/v1"

type keyset struct {
	ec  *ecdsa.PrivateKey
	rsa *rsa.PrivateKey
	ed  ed25519.PrivateKey
}

func newKeyset(t *testing.T) keyset {
	t.Helper()
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return keyset{ec: ec, rsa: rk, ed: ed}
}

func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (k keyset) jwksJSON() []byte {
	x, y := make([]byte, 32), make([]byte, 32)
	k.ec.X.FillBytes(x)
	k.ec.Y.FillBytes(y)
	set := map[string]any{"keys": []map[string]any{
		{"kty": "EC", "crv": "P-256", "kid": "ec1", "alg": "ES256", "use": "sig", "x": enc(x), "y": enc(y)},
		{"kty": "RSA", "kid": "rsa1", "alg": "RS256", "n": enc(k.rsa.N.Bytes()), "e": enc(big.NewInt(int64(k.rsa.E)).Bytes())},
		{"kty": "OKP", "crv": "Ed25519", "kid": "ed1", "x": enc(k.ed.Public().(ed25519.PublicKey))},
		// Skipped: encryption key, and an unsupported curve.
		{"kty": "RSA", "kid": "enc1", "use": "enc", "n": enc(k.rsa.N.Bytes()), "e": "AQAB"},
		{"kty": "EC", "crv": "P-384", "kid": "p384", "x": "AA", "y": "AA"},
	}}
	b, _ := json.Marshal(set)
	return b
}

func claims(mod func(jwt.MapClaims)) jwt.MapClaims {
	c := jwt.MapClaims{
		"sub": "6f1c1f0e-0000-4000-8000-000000000001", "email": "ops@example.com", "role": "authenticated",
		"aud": "authenticated", "iss": testIss, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
	}
	if mod != nil {
		mod(c)
	}
	return c
}

func sign(t *testing.T, m jwt.SigningMethod, kid string, key any, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(m, c)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func jwksServer(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestSupabaseAsymmetricKeys(t *testing.T) {
	ks := newKeyset(t)
	srv, hits := jwksServer(t, ks.jwksJSON())
	i := &Issuer{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Minute,
		Supabase: &Supabase{Issuer: testIss, JWKS: &JWKS{URL: srv.URL}}}
	ctx := context.Background()
	for name, tok := range map[string]string{
		"ES256": sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(nil)),
		"RS256": sign(t, jwt.SigningMethodRS256, "rsa1", ks.rsa, claims(nil)),
		"EdDSA": sign(t, jwt.SigningMethodEdDSA, "ed1", ks.ed, claims(nil)),
	} {
		c, supa, err := i.Verify(ctx, tok)
		if err != nil || !supa || c.UserID != "6f1c1f0e-0000-4000-8000-000000000001" || c.Email != "ops@example.com" {
			t.Fatalf("%s: claims=%+v supabase=%v err=%v", name, c, supa, err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("key set fetched %d times, want 1 (cached)", n)
	}
	// The local issuer still works alongside Supabase.
	local, _, _ := i.Issue("u1", "a@b.c")
	if c, supa, err := i.Verify(ctx, local); err != nil || supa || c.UserID != "u1" {
		t.Fatalf("local token: %v %v %v", c, supa, err)
	}
}

func TestSupabaseRejects(t *testing.T) {
	ks := newKeyset(t)
	other := newKeyset(t)
	srv, _ := jwksServer(t, ks.jwksJSON())
	i := &Issuer{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Minute,
		Supabase: &Supabase{Issuer: testIss, JWKS: &JWKS{URL: srv.URL}}}
	ecPub, _ := json.Marshal(ks.jwksJSON())
	cases := map[string]string{
		"wrong issuer":       sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["iss"] = "https://evil.supabase.co/auth/v1" })),
		"wrong audience":     sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["aud"] = "droidfleet-api" })),
		"anon role":          sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["role"] = "anon" })),
		"service_role":       sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["role"] = "service_role" })),
		"anonymous sign-in":  sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["is_anonymous"] = true })),
		"no sub":             sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { delete(c, "sub") })),
		"expired":            sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() })),
		"no exp":             sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { delete(c, "exp") })),
		"issued in future":   sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(func(c jwt.MapClaims) { c["iat"] = time.Now().Add(time.Hour).Unix() })),
		"foreign key":        sign(t, jwt.SigningMethodES256, "ec1", other.ec, claims(nil)),
		"no kid":             sign(t, jwt.SigningMethodES256, "", ks.ec, claims(nil)),
		"unknown kid":        sign(t, jwt.SigningMethodES256, "nope", ks.ec, claims(nil)),
		"kid/alg mismatch":   sign(t, jwt.SigningMethodRS256, "ec1", ks.rsa, claims(nil)),
		"skipped enc key":    sign(t, jwt.SigningMethodRS256, "enc1", ks.rsa, claims(nil)),
		"HS256 without key":  sign(t, jwt.SigningMethodHS256, "", []byte("0123456789abcdef0123456789abcdef"), claims(nil)),
		"HS256 key confused": sign(t, jwt.SigningMethodHS256, "ec1", ecPub, claims(nil)),
		"alg none":           sign(t, jwt.SigningMethodNone, "ec1", jwt.UnsafeAllowNoneSignatureType, claims(nil)),
	}
	for name, tok := range cases {
		if c, _, err := i.Verify(context.Background(), tok); err == nil {
			t.Errorf("%s: accepted (claims %+v)", name, c)
		}
	}
	// A Supabase token is not accepted when Supabase is not configured.
	plain := &Issuer{Secret: i.Secret, TTL: time.Minute}
	if _, _, err := plain.Verify(context.Background(), sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(nil))); err == nil {
		t.Error("supabase token accepted without Supabase configured")
	}
}

func TestSupabaseLegacySecret(t *testing.T) {
	secret := []byte("legacy-supabase-jwt-secret-0123456789")
	i := &Issuer{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Minute,
		Supabase: &Supabase{Issuer: testIss, Secret: secret}}
	tok := sign(t, jwt.SigningMethodHS256, "", secret, claims(nil))
	if _, supa, err := i.Verify(context.Background(), tok); err != nil || !supa {
		t.Fatalf("legacy HS256: supabase=%v err=%v", supa, err)
	}
	// Without JWKS configured, asymmetric tokens are refused.
	ks := newKeyset(t)
	if _, _, err := i.Verify(context.Background(), sign(t, jwt.SigningMethodES256, "ec1", ks.ec, claims(nil))); err == nil {
		t.Fatal("ES256 accepted with no JWKS configured")
	}
}

func TestJWKSRefreshIsRateLimited(t *testing.T) {
	ks := newKeyset(t)
	srv, hits := jwksServer(t, ks.jwksJSON())
	j := &JWKS{URL: srv.URL, MinRefresh: time.Hour}
	ctx := context.Background()
	if _, err := j.Key(ctx, "ec1", "ES256"); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := j.Key(ctx, "forged-kid", "ES256"); err == nil {
			t.Fatal("unknown kid accepted")
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("unknown key ids caused %d fetches, want 1", n)
	}
}

func TestJWKSRotationAndOutage(t *testing.T) {
	first := newKeyset(t)
	var body atomic.Value
	body.Store(first.jwksJSON())
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(body.Load().([]byte))
	}))
	defer srv.Close()
	j := &JWKS{URL: srv.URL, TTL: time.Millisecond, MinRefresh: time.Millisecond, MaxStale: time.Hour}
	ctx := context.Background()
	if _, err := j.Key(ctx, "ec1", "ES256"); err != nil {
		t.Fatal(err)
	}
	// Provider outage: the last good set keeps working within MaxStale.
	down.Store(true)
	time.Sleep(5 * time.Millisecond)
	if _, err := j.Key(ctx, "ec1", "ES256"); err != nil {
		t.Fatalf("stale key refused during outage: %v", err)
	}
	// Rotation: the provider now publishes only a new key, ec2; ec1 is retired.
	down.Store(false)
	rotated := strings.ReplaceAll(string(newKeyset(t).jwksJSON()), `"ec1"`, `"ec2"`)
	body.Store([]byte(rotated))
	time.Sleep(5 * time.Millisecond)
	if _, err := j.Key(ctx, "ec2", "ES256"); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	if _, err := j.Key(ctx, "ec1", "ES256"); err == nil {
		t.Fatal("retired key still accepted after rotation")
	}
	// Outage longer than MaxStale: refuse.
	j2 := &JWKS{URL: srv.URL, MaxStale: time.Nanosecond, TTL: time.Nanosecond, MinRefresh: time.Nanosecond}
	down.Store(true)
	if _, err := j2.Key(ctx, "ec2", "ES256"); err == nil {
		t.Fatal("key returned with provider down and nothing cached")
	}
}

func TestParseJWKSRejectsBadKeys(t *testing.T) {
	for name, body := range map[string]string{
		"off-curve EC": `{"keys":[{"kty":"EC","crv":"P-256","kid":"a","x":"` + enc(make([]byte, 32)) + `","y":"` + enc(append(make([]byte, 31), 1)) + `"}]}`,
		"short RSA":    `{"keys":[{"kty":"RSA","kid":"a","n":"` + enc(make([]byte, 64)) + `","e":"AQAB"}]}`,
		"bad Ed25519":  `{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"a","x":"AAAA"}]}`,
		"not JSON":     `nope`,
	} {
		if _, err := parseJWKS([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
