package server

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
)

// LocalOwner is the single implicit user of the desktop app (ADR 0006 local mode).
type LocalOwner struct {
	TenantID string
	UserID   string
	Email    string
}

// LocalOwnerEmail identifies the desktop owner. It cannot sign in with a password: local mode disables
// password login and the stored hash is of a random value that is discarded.
const LocalOwnerEmail = "owner@desktop.local"

const localTenantSlug = "local"

// BootstrapLocal creates, once, the desktop tenant with its owner and the built-in mock catalog, and returns
// the owner. It is idempotent and refuses to run outside local mode.
func (s *Server) BootstrapLocal(ctx context.Context) (LocalOwner, error) {
	if !s.cfg.LocalMode {
		return LocalOwner{}, errors.New("BootstrapLocal requires local mode")
	}
	o := LocalOwner{Email: LocalOwnerEmail}
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT t.id::text, u.id::text FROM tenants t
			JOIN memberships m ON m.tenant_id = t.id AND m.role = 'owner'
			JOIN users u ON u.id = m.user_id AND u.email = $1
			WHERE t.slug = $2`, LocalOwnerEmail, localTenantSlug).Scan(&o.TenantID, &o.UserID)
		if err == nil {
			// Installs from before the avd engine get its catalog entries on their next start.
			return s.ensureAVDCatalog(ctx, tx, o.TenantID)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		hash, err := auth.HashPassword(auth.RandomToken("", 32))
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tenants(name, slug, is_demo, settings) VALUES ('This computer', $1, false, '{"artifact_retention_days":14,"reserve_pct":20}') RETURNING id::text`,
			localTenantSlug).Scan(&o.TenantID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO users(email, display_name, password_hash) VALUES ($1, 'Owner', $2) RETURNING id::text`,
			LocalOwnerEmail, hash).Scan(&o.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memberships(tenant_id,user_id,role) VALUES ($1,$2,'owner')`, o.TenantID, o.UserID); err != nil {
			return err
		}
		if err := s.seedCatalog(ctx, tx, o.TenantID, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, o.TenantID, "system", "desktop", "tenant.bootstrap_local", "tenant", o.TenantID, "success", "", nil)
	})
	return o, err
}

// IssueAccessToken mints a short-lived access token for a user (used by the desktop shell for its owner).
func (s *Server) IssueAccessToken(userID, email string) (string, time.Time, error) {
	return s.issuer.Issue(userID, email)
}

// CreateEnrollmentToken stores a single-use worker enrollment token for a tenant and returns it.
func (s *Server) CreateEnrollmentToken(ctx context.Context, tenantID, name string, ttl time.Duration) (string, error) {
	tok := auth.RandomToken("dfe_", 32)
	err := s.db.System(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO enrollment_tokens(tenant_id,name,token_hash,expires_at) VALUES ($1,$2,$3,$4)`,
			tenantID, name, auth.HashToken(tok), time.Now().Add(ttl))
		return err
	})
	return tok, err
}
