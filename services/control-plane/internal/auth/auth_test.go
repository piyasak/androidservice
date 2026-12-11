package auth

import (
	"context"
	"testing"
	"time"
)

func TestPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse battery") || CheckPassword(h, "wrong password!") {
		t.Fatal("password check broken")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestTokens(t *testing.T) {
	i := &Issuer{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Minute}
	tok, _, err := i.Issue("u1", "a@b.c")
	if err != nil {
		t.Fatal(err)
	}
	c, sb, err := i.Verify(context.Background(), tok)
	if err != nil || c.UserID != "u1" || sb {
		t.Fatal(err)
	}
	other := &Issuer{Secret: []byte("ffffffffffffffffffffffffffffffff"), TTL: time.Minute}
	if _, _, err := other.Verify(context.Background(), tok); err == nil {
		t.Fatal("token verified with wrong secret")
	}
	expired := &Issuer{Secret: i.Secret, TTL: -time.Minute}
	et, _, _ := expired.Issue("u1", "")
	if _, _, err := i.Verify(context.Background(), et); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestTickets(t *testing.T) {
	s := []byte("secret-secret-secret-secret-secret")
	tk := SignTicket(s, Ticket{Purpose: "stream", TenantID: "t", Scope: "view", Exp: time.Now().Add(time.Minute).Unix()})
	if _, err := VerifyTicket(s, tk, "stream"); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyTicket(s, tk, "events"); err == nil {
		t.Fatal("purpose not enforced")
	}
	if _, err := VerifyTicket(s, tk[:len(tk)-2]+"xx", "stream"); err == nil {
		t.Fatal("tampered ticket accepted")
	}
	old := SignTicket(s, Ticket{Purpose: "stream", Exp: time.Now().Add(-time.Second).Unix()})
	if _, err := VerifyTicket(s, old, "stream"); err == nil {
		t.Fatal("expired ticket accepted")
	}
	exp := time.Now().Add(time.Minute).Unix()
	sig := SignURL(s, "t1", "a1", exp)
	if !CheckURL(s, "t1", "a1", exp, sig) || CheckURL(s, "t2", "a1", exp, sig) {
		t.Fatal("signed url must bind tenant")
	}
}

func TestRBAC(t *testing.T) {
	if Can("viewer", PermDeviceControl) || !Can("operator", PermDeviceControl) || Can("operator", PermWorkerManage) {
		t.Fatal("rbac matrix wrong")
	}
	if Can("auditor", PermRunExecute) || !Can("auditor", PermAuditRead) || Can("admin", PermUserManage) {
		t.Fatal("rbac matrix wrong")
	}
}
