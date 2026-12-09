package entitlement

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	v, err := NewVerifier(map[string]string{"k1": base64.StdEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p := Payload{TenantID: "t1", Plan: "pilot-30", MaxDevices: 30, MaxConcurrentRuns: 10, MaxWorkers: 3, ValidFrom: now.Add(-time.Hour), ValidUntil: now.Add(time.Hour)}
	s, _ := Sign("k1", priv, p)
	if got, err := v.Verify(s, "t1", now); err != nil || got.MaxDevices != 30 {
		t.Fatal(err)
	}
	if _, err := v.Verify(s, "t2", now); err == nil {
		t.Fatal("tenant binding not enforced")
	}
	if _, err := v.Verify(s, "t1", now.Add(2*time.Hour)); err == nil {
		t.Fatal("expiry not enforced")
	}
	tampered := s
	tampered.Payload = base64.StdEncoding.EncodeToString([]byte(`{"tenant_id":"t1","plan":"x","max_devices":100000}`))
	if _, err := v.Verify(tampered, "t1", now); err == nil {
		t.Fatal("tampered payload accepted")
	}
	s.KeyID = "unknown"
	if _, err := v.Verify(s, "t1", now); err == nil {
		t.Fatal("unknown key accepted")
	}
}
