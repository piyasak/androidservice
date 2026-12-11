package server

import (
	"net/http"
	"time"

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
