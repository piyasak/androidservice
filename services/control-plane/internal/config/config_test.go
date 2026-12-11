package config

import (
	"strings"
	"testing"
)

func baseEnv(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x@127.0.0.1/x")
	t.Setenv("JWT_SECRET", strings.Repeat("a", 32))
	t.Setenv("SECRETS_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
}

func TestSupabaseConfig(t *testing.T) {
	baseEnv(t)
	t.Setenv("AUTH_MODE", "supabase")
	t.Setenv("SUPABASE_URL", "https://abcdefghijklmnopqrst.supabase.co/")
	t.Setenv("SUPABASE_PUBLISHABLE_KEY", "sb_publishable_example")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SupabaseURL != "https://abcdefghijklmnopqrst.supabase.co" || c.SupabasePublishableKey != "sb_publishable_example" || c.SupabaseJWTSecret != nil {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestSupabaseConfigRejects(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"missing url":         {"SUPABASE_URL": ""},
		"http url":            {"SUPABASE_URL": "http://abc.supabase.co"},
		"url with path":       {"SUPABASE_URL": "https://abc.supabase.co/auth/v1"},
		"url with userinfo":   {"SUPABASE_URL": "https://u:p@abc.supabase.co"},
		"missing key":         {"SUPABASE_PUBLISHABLE_KEY": ""},
		"secret key as key":   {"SUPABASE_PUBLISHABLE_KEY": "sb_secret_abc"},
		"short legacy secret": {"SUPABASE_JWT_SECRET": "short"},
	} {
		t.Run(name, func(t *testing.T) {
			baseEnv(t)
			t.Setenv("AUTH_MODE", "supabase")
			t.Setenv("SUPABASE_URL", "https://abc.supabase.co")
			t.Setenv("SUPABASE_PUBLISHABLE_KEY", "sb_publishable_example")
			t.Setenv("SUPABASE_ANON_KEY", "")
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestSupabaseConfigLoopbackHTTP(t *testing.T) {
	baseEnv(t)
	t.Setenv("AUTH_MODE", "supabase")
	t.Setenv("SUPABASE_URL", "http://127.0.0.1:54321")
	t.Setenv("SUPABASE_ANON_KEY", "legacy-anon-jwt")
	t.Setenv("SUPABASE_PUBLISHABLE_KEY", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SupabasePublishableKey != "legacy-anon-jwt" {
		t.Fatalf("anon key fallback: %q", c.SupabasePublishableKey)
	}
}
