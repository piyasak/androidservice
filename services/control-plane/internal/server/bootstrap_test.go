package server

import (
	"context"
	"errors"
	"testing"
)

func TestBootstrapOwnerLocal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ok := BootstrapRequest{TenantName: "Acme Mobile QA", TenantSlug: "acme", Email: "Lead@Acme.example", Password: "a-strong-owner-password"}

	for name, req := range map[string]BootstrapRequest{
		"bad slug":       {TenantName: ok.TenantName, TenantSlug: "Acme!", Email: ok.Email, Password: ok.Password},
		"bad email":      {TenantName: ok.TenantName, TenantSlug: ok.TenantSlug, Email: "nobody", Password: ok.Password},
		"no name":        {TenantSlug: ok.TenantSlug, Email: ok.Email, Password: ok.Password},
		"short password": {TenantName: ok.TenantName, TenantSlug: ok.TenantSlug, Email: ok.Email, Password: "short"},
		"existing user":  {TenantName: ok.TenantName, TenantSlug: ok.TenantSlug, Email: "owner@demo.local", Password: ok.Password},
		"taken slug":     {TenantName: ok.TenantName, TenantSlug: "demo", Email: ok.Email, Password: ok.Password},
	} {
		if _, err := e.s.BootstrapOwner(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	res, err := e.s.BootstrapOwner(ctx, ok)
	if err != nil {
		t.Fatal(err)
	}
	// The new owner signs in with the password and owns the new (non-demo) tenant, which has the mock catalog.
	e.tokens["lead"] = loginAs(e, "lead@acme.example", ok.Password)
	me := e.req(200, "lead", "GET", "/api/v1/me", nil)
	ms := me["memberships"].([]any)
	if len(ms) != 1 {
		t.Fatalf("memberships: %v", ms)
	}
	m := ms[0].(map[string]any)
	if m["id"] != res.TenantID || m["role"] != "owner" || m["is_demo"] != false || m["slug"] != "acme" {
		t.Fatalf("membership: %v", m)
	}
	var images int
	e.sysQuery(`SELECT count(*) FROM android_images WHERE tenant_id = '`+res.TenantID+`' AND engine = 'mock'`, &images)
	if images == 0 {
		t.Fatal("no mock catalog in the bootstrapped tenant")
	}
	var audits int
	e.sysQuery(`SELECT count(*) FROM audit_events WHERE action = 'tenant.bootstrap' AND tenant_id = '`+res.TenantID+`'`, &audits)
	if audits != 1 {
		t.Fatalf("bootstrap audit events = %d", audits)
	}

	// One-time: once a real owner exists, further owners come through invitations.
	again := BootstrapRequest{TenantName: "Second", TenantSlug: "second", Email: "other@acme.example", Password: ok.Password}
	if _, err := e.s.BootstrapOwner(ctx, again); !errors.Is(err, ErrAlreadyBootstrapped) {
		t.Fatalf("second bootstrap: %v", err)
	}
}

func TestBootstrapOwnerSupabase(t *testing.T) {
	sb := newFakeSupabase(t)
	e := newEnv(t, sb.configure)
	ctx := context.Background()
	req := BootstrapRequest{TenantName: "Acme", TenantSlug: "acme", Email: "lead@acme.example", Password: "a-strong-owner-password"}
	if _, err := e.s.BootstrapOwner(ctx, req); err == nil {
		t.Fatal("password accepted in supabase mode")
	}
	req.Password = ""
	res, err := e.s.BootstrapOwner(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// The owner row has no password; the first Supabase sign-in with the confirmed address links it.
	var hasPassword bool
	e.sysQuery(`SELECT password_hash IS NOT NULL FROM users WHERE id = '`+res.UserID+`'`, &hasPassword)
	if hasPassword {
		t.Fatal("supabase-mode owner has a password")
	}
	e.tokens["lead"] = sb.session("00000000-0000-4000-8000-00000000b001", "lead@acme.example", true, nil)
	me := e.req(200, "lead", "GET", "/api/v1/me", nil)
	if ms := me["memberships"].([]any); len(ms) != 1 || ms[0].(map[string]any)["role"] != "owner" {
		t.Fatalf("memberships: %v", ms)
	}
}

func loginAs(e *env, email, password string) string {
	e.t.Helper()
	code, out := e.call("", "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": password})
	tok, _ := out["access_token"].(string)
	if code != 200 || tok == "" {
		e.t.Fatalf("login %s: %d %v", email, code, out)
	}
	return tok
}
