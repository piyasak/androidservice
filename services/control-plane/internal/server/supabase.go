package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
)

// supabaseVerifier returns the Supabase token verifier for AUTH_MODE=supabase, or nil.
func supabaseVerifier(cfg *config.Config) *auth.Supabase {
	if cfg.AuthMode != "supabase" || cfg.LocalMode {
		return nil
	}
	return &auth.Supabase{
		Issuer: cfg.SupabaseURL + "/auth/v1",
		Secret: cfg.SupabaseJWTSecret,
		JWKS: &auth.JWKS{
			URL:    cfg.SupabaseURL + "/auth/v1/.well-known/jwks.json",
			Client: &http.Client{Timeout: 10 * time.Second},
		},
	}
}

// errNotInvited is returned for a valid Supabase sign-in that matches no invited user.
var errNotInvited = errf(403, "not_invited", "this account has not been invited; ask a tenant owner to add your email address")

// supabaseLinker links a Supabase identity to an invited DroidFleet user on first sign-in.
//
// Linking is invite-only. An owner or admin first adds the email address to a tenant (POST /users), which creates a
// users row with no external_id. On the first sign-in with that address the Supabase user id is stored in
// users.external_id, and from then on `sub` alone identifies the user. The address must be confirmed: it is read
// from Supabase Auth's /user endpoint (email_confirmed_at), not trusted from token claims. Nothing here creates
// users, tenants or memberships, so open sign-ups on the Supabase project grant no access.
type supabaseLinker struct {
	url    string // SUPABASE_URL
	key    string // publishable key, sent as the apikey header
	client *http.Client

	mu     sync.Mutex
	recent map[string]time.Time // sub -> last failed attempt, so uninvited accounts don't hit Supabase on every request
	clock  func() time.Time     // guarded by mu; replaced in tests
}

// linkRetry is how long a failed link attempt is remembered before Supabase is asked again.
const linkRetry = 30 * time.Second

func newSupabaseLinker(cfg *config.Config) *supabaseLinker {
	if cfg.AuthMode != "supabase" || cfg.LocalMode {
		return nil
	}
	return &supabaseLinker{url: cfg.SupabaseURL, key: cfg.SupabasePublishableKey,
		client: &http.Client{Timeout: 10 * time.Second}, recent: map[string]time.Time{}, clock: time.Now}
}

type supabaseUser struct {
	ID               string     `json:"id"`
	Email            string     `json:"email"`
	EmailConfirmedAt *time.Time `json:"email_confirmed_at"`
	IsAnonymous      bool       `json:"is_anonymous"`
}

// fetchUser asks Supabase Auth who the token belongs to. It also proves the session is still live there.
func (l *supabaseLinker) fetchUser(ctx context.Context, tok string) (supabaseUser, error) {
	var u supabaseUser
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.url+"/auth/v1/user", nil)
	if err != nil {
		return u, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("apikey", l.key)
	resp, err := l.client.Do(req)
	if err != nil {
		return u, fmt.Errorf("supabase user: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return u, fmt.Errorf("supabase user: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return u, fmt.Errorf("supabase user: %w", err)
	}
	return u, nil
}

// throttled reports whether sub failed to link within linkRetry.
func (l *supabaseLinker) throttled(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.recent[sub]
	return ok && l.clock().Sub(t) < linkRetry
}

func (l *supabaseLinker) failed(sub string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	if len(l.recent) >= 10000 {
		for k, t := range l.recent {
			if now.Sub(t) >= linkRetry {
				delete(l.recent, k)
			}
		}
		if len(l.recent) >= 10000 {
			l.recent = map[string]time.Time{}
		}
	}
	l.recent[sub] = now
}

// linkSupabase links the Supabase identity in tok/claims to an invited user and returns that user.
func (s *Server) linkSupabase(ctx context.Context, tok string, claims *auth.Claims) (User, error) {
	l := s.supabase
	if l == nil {
		return User{}, errUnauthorized
	}
	if l.throttled(claims.UserID) {
		return User{}, errNotInvited
	}
	u, err := s.tryLink(ctx, tok, claims)
	if err != nil {
		l.failed(claims.UserID)
	}
	return u, err
}

func (s *Server) tryLink(ctx context.Context, tok string, claims *auth.Claims) (User, error) {
	su, err := s.supabase.fetchUser(ctx, tok)
	if err != nil {
		return User{}, errUnauthorized
	}
	email := strings.ToLower(strings.TrimSpace(su.Email))
	if su.ID != claims.UserID || su.IsAnonymous || email == "" {
		return User{}, errUnauthorized
	}
	if su.EmailConfirmedAt == nil {
		return User{}, errf(403, "email_unconfirmed", "confirm your email address before signing in")
	}
	var u User
	var linked bool // already linked by another request
	err = s.db.System(ctx, func(tx pgx.Tx) error {
		// Only a not-yet-linked, enabled user with at least one membership (an invitation) can be claimed.
		err := tx.QueryRow(ctx, `UPDATE users u SET external_id = $1
			WHERE lower(u.email) = $2 AND u.external_id IS NULL AND NOT u.disabled
			  AND EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id)
			RETURNING u.id::text, u.email, u.display_name`, claims.UserID, email).Scan(&u.ID, &u.Email, &u.DisplayName)
		if errors.Is(err, pgx.ErrNoRows) {
			// A concurrent request may have linked this identity a moment ago.
			if tx.QueryRow(ctx, `SELECT id::text, email, display_name FROM users WHERE external_id = $1 AND NOT disabled`,
				claims.UserID).Scan(&u.ID, &u.Email, &u.DisplayName) == nil {
				linked = true
				return nil
			}
			return errNotInvited
		}
		if err != nil {
			return err
		}
		if linked {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT tenant_id::text FROM memberships WHERE user_id = $1`, u.ID)
		if err != nil {
			return err
		}
		tenants, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, tid := range tenants {
			if err := s.audit(ctx, tx, tid, "user", u.ID, "auth.supabase_link", "user", u.ID, "success", requestID(ctx),
				map[string]any{"email": u.Email}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}
