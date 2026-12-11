package server

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
)

// BootstrapRequest names the first real tenant and its owner.
type BootstrapRequest struct {
	TenantName string
	TenantSlug string
	Email      string
	// Password is required with AUTH_MODE=local and refused with AUTH_MODE=supabase. There the owner signs in
	// through Supabase with this (confirmed) email address and is linked on first sign-in.
	Password string
}

// BootstrapResult identifies what BootstrapOwner created.
type BootstrapResult struct {
	TenantID string
	UserID   string
}

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ErrAlreadyBootstrapped is returned once any non-demo tenant has an owner: further users are invited from the
// UI (Settings > Users) by that owner, so this path cannot be used to add owners behind their back.
var ErrAlreadyBootstrapped = errors.New("an owner of a non-demo tenant already exists; invite users from Settings > Users")

// BootstrapOwner creates the first non-demo tenant, its owner and the built-in mock catalog, in one transaction.
func (s *Server) BootstrapOwner(ctx context.Context, req BootstrapRequest) (BootstrapResult, error) {
	var res BootstrapResult
	if s.cfg.LocalMode {
		return res, errors.New("the desktop app bootstraps its own owner")
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	req.TenantName = strings.TrimSpace(req.TenantName)
	if !strings.Contains(req.Email, "@") || len(req.Email) > 254 {
		return res, errors.New("a valid owner email is required")
	}
	if req.TenantName == "" || len(req.TenantName) > 200 {
		return res, errors.New("a tenant name of 1-200 characters is required")
	}
	if !slugRE.MatchString(req.TenantSlug) {
		return res, errors.New("tenant slug must be 2-63 lowercase letters, digits or hyphens")
	}
	var hash *string
	switch s.cfg.AuthMode {
	case "supabase":
		if req.Password != "" {
			return res, errors.New("AUTH_MODE=supabase: the owner signs in through Supabase; do not set a password")
		}
	default:
		h, err := auth.HashPassword(req.Password)
		if err != nil {
			return res, fmt.Errorf("owner password: %w", err)
		}
		hash = &h
	}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		// Serialise concurrent bootstraps so two cannot both see "no owner yet".
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727002)`); err != nil {
			return err
		}
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN tenants t ON t.id = m.tenant_id
			WHERE m.role = 'owner' AND NOT t.is_demo)`).Scan(&owned); err != nil {
			return err
		}
		if owned {
			return ErrAlreadyBootstrapped
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tenants(name, slug, is_demo, settings) VALUES ($1, $2, false, '{"artifact_retention_days":14,"reserve_pct":20}') RETURNING id::text`,
			req.TenantName, req.TenantSlug).Scan(&res.TenantID); err != nil {
			if dbx.IsUniqueViolation(err) {
				return fmt.Errorf("tenant slug %q is taken", req.TenantSlug)
			}
			return fmt.Errorf("create tenant: %w", err)
		}
		// A new account only: taking over an existing one (and its password or Supabase link) is not bootstrapping.
		if err := tx.QueryRow(ctx, `INSERT INTO users(email, display_name, password_hash) VALUES ($1, 'Owner', $2) RETURNING id::text`,
			req.Email, hash).Scan(&res.UserID); err != nil {
			if dbx.IsUniqueViolation(err) {
				return fmt.Errorf("a user with email %s already exists; choose another address", req.Email)
			}
			return fmt.Errorf("create owner: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memberships(tenant_id, user_id, role) VALUES ($1, $2, 'owner')`, res.TenantID, res.UserID); err != nil {
			return err
		}
		if err := s.seedCatalog(ctx, tx, res.TenantID, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, res.TenantID, "system", "bootstrap", "tenant.bootstrap", "tenant", res.TenantID, "success", "",
			map[string]any{"owner": req.Email, "auth_mode": s.cfg.AuthMode})
	})
	return res, err
}
