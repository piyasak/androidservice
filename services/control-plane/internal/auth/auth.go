// Package auth implements passwords, access tokens, scoped tickets, worker credentials and RBAC.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP 2023 minimums: m=19MiB, t=2, p=1).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
)

// HashPassword returns an encoded Argon2id hash.
func HashPassword(pw string) (string, error) {
	if len(pw) < 8 {
		return "", errors.New("password must be at least 8 characters")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(k)), nil
}

// CheckPassword verifies a password against an encoded hash in constant time.
func CheckPassword(encoded, pw string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// RandomToken returns a URL-safe random token with prefix.
func RandomToken(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// HashToken is used for enrollment tokens and worker credentials (high-entropy, so SHA-256 suffices).
func HashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// Claims of an access token. Role and IsAnonymous are only set by Supabase.
type Claims struct {
	UserID      string `json:"sub"`
	Email       string `json:"email,omitempty"`
	Role        string `json:"role,omitempty"`
	IsAnonymous bool   `json:"is_anonymous,omitempty"`
	jwt.RegisteredClaims
}

// Issuer signs and verifies access tokens.
type Issuer struct {
	Secret   []byte
	TTL      time.Duration
	Supabase *Supabase // nil unless AUTH_MODE=supabase
}

// Supabase describes how to verify tokens issued by Supabase Auth.
type Supabase struct {
	Issuer string // <SUPABASE_URL>/auth/v1, checked against the iss claim
	// Secret is the legacy shared HS256 secret. Leave it empty once the project uses asymmetric signing keys:
	// HS256 tokens are then refused outright.
	Secret []byte
	JWKS   *JWKS // asymmetric keys (ES256, RS256, EdDSA)
}

// Issue creates an HS256 access token.
func (i *Issuer) Issue(userID, email string) (string, time.Time, error) {
	exp := time.Now().Add(i.TTL)
	c := Claims{UserID: userID, Email: email, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: "droidfleet", Audience: jwt.ClaimStrings{"droidfleet-api"}, ExpiresAt: jwt.NewNumericDate(exp),
		IssuedAt: jwt.NewNumericDate(time.Now()), ID: RandomToken("", 9),
	}}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(i.Secret)
	return s, exp, err
}

// Verify validates a local token. When Supabase is configured, Supabase tokens are accepted too and returned
// with supabase=true so the caller maps `sub` to users.external_id.
func (i *Issuer) Verify(ctx context.Context, tok string) (c *Claims, supabase bool, err error) {
	cl := &Claims{}
	_, err = jwt.ParseWithClaims(tok, cl, func(*jwt.Token) (any, error) { return i.Secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(),
		jwt.WithIssuer("droidfleet"), jwt.WithAudience("droidfleet-api"))
	if err == nil {
		return cl, false, nil
	}
	if i.Supabase == nil {
		return nil, false, err
	}
	cl, err = i.Supabase.verify(ctx, tok)
	if err != nil {
		return nil, false, err
	}
	return cl, true, nil
}

func (s *Supabase) verify(ctx context.Context, tok string) (*Claims, error) {
	var methods []string
	if len(s.Secret) > 0 {
		methods = append(methods, "HS256")
	}
	if s.JWKS != nil {
		methods = append(methods, "ES256", "RS256", "EdDSA")
	}
	if len(methods) == 0 {
		return nil, errors.New("supabase: no verification key configured")
	}
	cl := &Claims{}
	_, err := jwt.ParseWithClaims(tok, cl, func(t *jwt.Token) (any, error) {
		alg := t.Method.Alg()
		if alg == "HS256" {
			return s.Secret, nil
		}
		kid, _ := t.Header["kid"].(string)
		return s.JWKS.Key(ctx, kid, alg)
	}, jwt.WithValidMethods(methods), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(30*time.Second),
		jwt.WithIssuer(s.Issuer), jwt.WithAudience("authenticated"))
	if err != nil {
		return nil, err
	}
	// Only signed-in users: not the anon key, not service_role, not anonymous sign-ins.
	if cl.Role != "authenticated" || cl.IsAnonymous || cl.UserID == "" {
		return nil, errors.New("supabase: token is not for a signed-in user")
	}
	return cl, nil
}

// Ticket is a short-lived, single-purpose capability (stream sessions, event sockets, artifact URLs).
type Ticket struct {
	Purpose  string `json:"p"` // stream, events
	TenantID string `json:"t"`
	UserID   string `json:"u"`
	DeviceID string `json:"d,omitempty"`
	WorkerID string `json:"w,omitempty"`
	Session  string `json:"s,omitempty"`
	Scope    string `json:"sc,omitempty"` // view, control
	Exp      int64  `json:"e"`
}

// SignTicket returns base64(json).base64(hmac).
func SignTicket(secret []byte, t Ticket) string {
	b, _ := json.Marshal(t)
	m := hmac.New(sha256.New, secret)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// VerifyTicket checks signature, purpose and expiry.
func VerifyTicket(secret []byte, s, purpose string) (Ticket, error) {
	var t Ticket
	body, sig, ok := strings.Cut(s, ".")
	if !ok {
		return t, errors.New("malformed ticket")
	}
	b, err1 := base64.RawURLEncoding.DecodeString(body)
	gotSig, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil {
		return t, errors.New("malformed ticket")
	}
	m := hmac.New(sha256.New, secret)
	m.Write(b)
	if !hmac.Equal(m.Sum(nil), gotSig) {
		return t, errors.New("bad ticket signature")
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, errors.New("malformed ticket")
	}
	if t.Purpose != purpose {
		return t, errors.New("ticket purpose mismatch")
	}
	if time.Now().Unix() > t.Exp {
		return t, errors.New("ticket expired")
	}
	return t, nil
}

// SignURL returns an HMAC signature binding resource, tenant and expiry (for artifact URLs).
func SignURL(secret []byte, tenantID, resourceID string, exp int64) string {
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "%s|%s|%d", tenantID, resourceID, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// CheckURL validates a signed URL.
func CheckURL(secret []byte, tenantID, resourceID string, exp int64, sig string) bool {
	if time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(SignURL(secret, tenantID, resourceID, exp)), []byte(sig))
}
