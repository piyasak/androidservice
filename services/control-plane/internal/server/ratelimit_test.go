package server

import (
	"net/http/httptest"
	"testing"
	"time"
)

func errCode(out map[string]any) string {
	if e, ok := out["error"].(map[string]any); ok {
		c, _ := e["code"].(string)
		return c
	}
	return ""
}

func TestKeyedLimiter(t *testing.T) {
	k := newKeyedLimiter(time.Hour, 3)
	for i := 0; i < 3; i++ {
		if !k.Allow("a") {
			t.Fatalf("attempt %d within burst denied", i)
		}
	}
	if k.Allow("a") {
		t.Fatal("attempt beyond burst allowed")
	}
	if !k.Allow("b") {
		t.Fatal("keys must be independent")
	}
}

func TestLoginLimiterKeys(t *testing.T) {
	l := newLoginLimiter()
	r := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	r.RemoteAddr = "203.0.113.7:5555"
	r.Header.Set("X-Forwarded-For", "198.51.100.1") // ignored: client-controlled
	n := 0
	for l.Allow(r, " Victim@Example.com ") {
		n++
	}
	if n != 10 {
		t.Fatalf("per-account burst = %d, want 10", n)
	}
	if l.Allow(r, "victim@example.com") {
		t.Fatal("email key must be case/space-insensitive")
	}
	if clientIP(r) != "203.0.113.7" {
		t.Fatalf("clientIP = %q", clientIP(r))
	}
}
