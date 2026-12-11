package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// JWKS fetches and caches the public signing keys of an identity provider (Supabase's asymmetric JWT keys at
// <SUPABASE_URL>/auth/v1/.well-known/jwks.json). Keys are refetched after TTL, or early when a token names an
// unknown key id, but never more often than MinRefresh, so forged key ids cannot be used to hammer the provider.
type JWKS struct {
	URL        string
	Client     *http.Client
	TTL        time.Duration // default 10m
	MinRefresh time.Duration // default 30s
	// MaxStale bounds how long the last good key set is used while the provider cannot be reached (default 1h).
	MaxStale time.Duration

	mu          sync.Mutex
	keys        map[string]jwk
	fetched     time.Time
	lastAttempt time.Time
}

type jwk struct {
	alg string // the JWT alg this key verifies: ES256, RS256 or EdDSA
	key any
}

// maxJWKSBytes caps the response body; a real key set is a few kilobytes.
const maxJWKSBytes = 256 << 10

// Key returns the public key for kid, checking that it verifies alg.
func (j *JWKS) Key(ctx context.Context, kid, alg string) (any, error) {
	if kid == "" {
		return nil, errors.New("jwks: token has no key id")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	k, ok := j.keys[kid]
	if !ok || now.Sub(j.fetched) > j.ttl() {
		if now.Sub(j.lastAttempt) >= j.minRefresh() {
			j.lastAttempt = now
			keys, err := j.fetch(ctx)
			if err == nil {
				j.keys, j.fetched = keys, now
			} else if now.Sub(j.fetched) > j.maxStale() {
				j.keys = nil
				return nil, err
			}
		}
		if now.Sub(j.fetched) > j.maxStale() {
			return nil, errors.New("jwks: key set unavailable")
		}
		k, ok = j.keys[kid]
	}
	if !ok {
		return nil, fmt.Errorf("jwks: unknown key id %q", kid)
	}
	if k.alg != alg {
		return nil, fmt.Errorf("jwks: key %q is for %s, token uses %s", kid, k.alg, alg)
	}
	return k.key, nil
}

func (j *JWKS) ttl() time.Duration        { return orDefault(j.TTL, 10*time.Minute) }
func (j *JWKS) minRefresh() time.Duration { return orDefault(j.MinRefresh, 30*time.Second) }
func (j *JWKS) maxStale() time.Duration   { return orDefault(j.MaxStale, time.Hour) }

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (j *JWKS) fetch(ctx context.Context) (map[string]jwk, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	c := j.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jwks: fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks: fetch: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, fmt.Errorf("jwks: read: %w", err)
	}
	if len(body) > maxJWKSBytes {
		return nil, errors.New("jwks: response too large")
	}
	return parseJWKS(body)
}

// parseJWKS decodes a JSON Web Key Set. Keys that are not signature keys, or of a type or curve this package
// does not verify, are skipped rather than failing the whole set.
func parseJWKS(body []byte) (map[string]jwk, error) {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Alg string `json:"alg"`
			Use string `json:"use"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("jwks: decode: %w", err)
	}
	out := map[string]jwk{}
	for _, k := range set.Keys {
		if k.Kid == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		var parsed jwk
		var err error
		switch {
		case k.Kty == "EC" && k.Crv == "P-256":
			parsed, err = ecKey(k.X, k.Y)
		case k.Kty == "RSA":
			parsed, err = rsaKey(k.N, k.E)
		case k.Kty == "OKP" && k.Crv == "Ed25519":
			parsed, err = edKey(k.X)
		default:
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("jwks: key %q: %w", k.Kid, err)
		}
		if k.Alg != "" && k.Alg != parsed.alg {
			continue
		}
		out[k.Kid] = parsed
	}
	return out, nil
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

func ecKey(xs, ys string) (jwk, error) {
	x, err1 := b64(xs)
	y, err2 := b64(ys)
	if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
		return jwk{}, errors.New("bad P-256 coordinates")
	}
	// ParseUncompressedPublicKey rejects points that are not on the curve.
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	if err != nil {
		return jwk{}, err
	}
	return jwk{alg: "ES256", key: pub}, nil
}

func rsaKey(ns, es string) (jwk, error) {
	n, err1 := b64(ns)
	e, err2 := b64(es)
	if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
		return jwk{}, errors.New("bad RSA parameters")
	}
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if pub.N.BitLen() < 2048 || pub.E < 3 || pub.E%2 == 0 {
		return jwk{}, errors.New("RSA key too weak")
	}
	return jwk{alg: "RS256", key: pub}, nil
}

func edKey(xs string) (jwk, error) {
	x, err := b64(xs)
	if err != nil || len(x) != ed25519.PublicKeySize {
		return jwk{}, errors.New("bad Ed25519 key")
	}
	return jwk{alg: "EdDSA", key: ed25519.PublicKey(x)}, nil
}
