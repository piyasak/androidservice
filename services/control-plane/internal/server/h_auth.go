package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
)

// dummyHash equalizes timing for unknown users.
var dummyHash, _ = auth.HashPassword("timing-equalizer-password")

func (s *Server) authConfig(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"mode": s.cfg.AuthMode, "version": Version}
	if s.supabase != nil {
		// Both are public by design: the browser needs them to talk to Supabase Auth.
		out["supabase_url"] = s.cfg.SupabaseURL
		out["supabase_publishable_key"] = s.cfg.SupabasePublishableKey
	}
	if s.cfg.LocalMode {
		out["local_mode"] = true
		if s.cfg.WSBase != "" {
			out["ws_base"] = s.cfg.WSBase
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, r, err)
		return
	}
	if s.cfg.LocalMode {
		writeErr(w, r, errf(400, "auth_mode", "password login is disabled in the desktop app"))
		return
	}
	if s.cfg.AuthMode != "local" {
		writeErr(w, r, errf(400, "auth_mode", "password login disabled; sign in with Supabase"))
		return
	}
	if !s.logins.Allow(r, req.Email) {
		w.Header().Set("Retry-After", "10")
		writeErr(w, r, errf(429, "rate_limited", "too many login attempts; try again later"))
		return
	}
	var id, email, hash string
	var disabled bool
	err := s.db.Pool.QueryRow(r.Context(), `SELECT id::text, email, coalesce(password_hash,''), disabled FROM users WHERE lower(email)=lower($1)`,
		strings.TrimSpace(req.Email)).Scan(&id, &email, &hash, &disabled)
	if err != nil {
		auth.CheckPassword(dummyHash, req.Password)
		writeErr(w, r, errf(401, "invalid_credentials", "invalid email or password"))
		return
	}
	if disabled || hash == "" || !auth.CheckPassword(hash, req.Password) {
		_ = s.db.System(r.Context(), func(tx pgx.Tx) error {
			var tid string
			if tx.QueryRow(r.Context(), `SELECT tenant_id::text FROM memberships WHERE user_id=$1 ORDER BY created_at LIMIT 1`, id).Scan(&tid) == nil {
				return s.audit(r.Context(), tx, tid, "user", id, "auth.login", "user", id, "denied", requestID(r.Context()), nil)
			}
			return nil
		})
		writeErr(w, r, errf(401, "invalid_credentials", "invalid email or password"))
		return
	}
	tok, exp, err := s.issuer.Issue(id, email)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_at": exp})
}

func (s *Server) memberships(ctx context.Context, userID string) (any, error) {
	var out any
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		js, err := allJSON(ctx, tx, `SELECT t.id, t.name, t.slug, t.is_demo, m.role FROM memberships m JOIN tenants t ON t.id=m.tenant_id
			WHERE m.user_id=$1 ORDER BY m.created_at`, userID)
		out = js
		return err
	})
	return out, err
}

func (s *Server) me(c *rc) error {
	ms, err := s.memberships(c.ctx, c.user.ID)
	if err != nil {
		return err
	}
	perms := map[string][]string{}
	for _, role := range []string{"owner", "admin", "operator", "viewer", "auditor"} {
		perms[role] = auth.Permissions(role)
	}
	return c.json(200, map[string]any{"user": c.user, "memberships": ms, "role_permissions": perms})
}

func (s *Server) listUsers(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT u.id, u.email, u.display_name, u.disabled, m.role, m.created_at FROM memberships m
			JOIN users u ON u.id=m.user_id WHERE m.tenant_id=$1 ORDER BY m.created_at`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) addUser(c *rc) error {
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Password    string `json:"password"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if !strings.Contains(req.Email, "@") || len(req.Email) > 254 {
		return badRequest("valid email required")
	}
	if !auth.ValidRole(req.Role) {
		return badRequest("role must be owner, admin, operator, viewer or auditor")
	}
	var userID string
	err := s.db.System(c.ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(c.ctx, `SELECT id::text FROM users WHERE email=$1`, req.Email).Scan(&userID)
		if err == pgx.ErrNoRows {
			var hash *string
			if req.Password != "" {
				h, err := auth.HashPassword(req.Password)
				if err != nil {
					return badRequest("%v", err)
				}
				hash = &h
			}
			err = tx.QueryRow(c.ctx, `INSERT INTO users(email, display_name, password_hash) VALUES ($1,$2,$3) RETURNING id::text`,
				req.Email, req.DisplayName, hash).Scan(&userID)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `INSERT INTO memberships(tenant_id, user_id, role) VALUES ($1,$2,$3)`, c.tenantID, userID, req.Role); err != nil {
			return err
		}
		return c.audit(s, tx, "user.add", "user", userID, map[string]any{"email": req.Email, "role": req.Role})
	})
	if err != nil {
		return err
	}
	return c.json(201, map[string]any{"id": userID, "email": req.Email, "role": req.Role})
}

func (s *Server) ownerGuard(ctx context.Context, tx pgx.Tx, tenantID, userID string) error {
	var owners int
	var role string
	if err := tx.QueryRow(ctx, `SELECT role FROM memberships WHERE tenant_id=$1 AND user_id=$2`, tenantID, userID).Scan(&role); err != nil {
		return err
	}
	if role != "owner" {
		return nil
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE tenant_id=$1 AND role='owner'`, tenantID).Scan(&owners); err != nil {
		return err
	}
	if owners <= 1 {
		return conflict("last_owner", "a tenant must keep at least one owner")
	}
	return nil
}

func (s *Server) patchUser(c *rc) error {
	uid, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if !auth.ValidRole(req.Role) {
		return badRequest("invalid role")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		if req.Role != "owner" {
			if err := s.ownerGuard(c.ctx, tx, c.tenantID, uid); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(c.ctx, `UPDATE memberships SET role=$3 WHERE tenant_id=$1 AND user_id=$2`, c.tenantID, uid, req.Role)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		if err := c.audit(s, tx, "user.role", "user", uid, map[string]any{"role": req.Role}); err != nil {
			return err
		}
		return c.json(200, map[string]any{"id": uid, "role": req.Role})
	})
}

func (s *Server) removeUser(c *rc) error {
	uid, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		if err := s.ownerGuard(c.ctx, tx, c.tenantID, uid); err != nil {
			return err
		}
		tag, err := tx.Exec(c.ctx, `DELETE FROM memberships WHERE tenant_id=$1 AND user_id=$2`, c.tenantID, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		if err := c.audit(s, tx, "user.remove", "user", uid, nil); err != nil {
			return err
		}
		c.w.WriteHeader(204)
		return nil
	})
}

func (s *Server) getSettings(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT id, name, slug, is_demo, settings FROM tenants WHERE id=$1`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

// TenantSettings are owner-editable.
type TenantSettings struct {
	ArtifactRetentionDays int    `json:"artifact_retention_days"`
	AIEnabled             bool   `json:"ai_enabled"`
	ReservePct            int    `json:"reserve_pct"`
	DisplayName           string `json:"display_name,omitempty"`
}

func (s *Server) putSettings(c *rc) error {
	var req TenantSettings
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if req.ArtifactRetentionDays < 1 || req.ArtifactRetentionDays > 365 {
		return badRequest("artifact_retention_days must be 1..365")
	}
	if req.ReservePct < 10 || req.ReservePct > 50 {
		return badRequest("reserve_pct must be 10..50")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		if req.DisplayName != "" {
			if _, err := tx.Exec(c.ctx, `UPDATE tenants SET name=$2 WHERE id=$1`, c.tenantID, req.DisplayName); err != nil {
				return err
			}
		}
		req.DisplayName = ""
		if _, err := tx.Exec(c.ctx, `UPDATE tenants SET settings=$2 WHERE id=$1`, c.tenantID, req); err != nil {
			return err
		}
		if err := c.audit(s, tx, "tenant.settings", "tenant", c.tenantID, map[string]any{"retention_days": req.ArtifactRetentionDays, "ai_enabled": req.AIEnabled}); err != nil {
			return err
		}
		return c.json(200, req)
	})
}

func (s *Server) tenantSettings(ctx context.Context, tx pgx.Tx, tenantID string) TenantSettings {
	st := TenantSettings{ArtifactRetentionDays: 14, ReservePct: 20}
	_ = tx.QueryRow(ctx, `SELECT coalesce((settings->>'artifact_retention_days')::int, 14), coalesce((settings->>'ai_enabled')::bool, false),
		coalesce((settings->>'reserve_pct')::int, 20) FROM tenants WHERE id=$1`, tenantID).Scan(&st.ArtifactRetentionDays, &st.AIEnabled, &st.ReservePct)
	return st
}

var _ = time.Now
