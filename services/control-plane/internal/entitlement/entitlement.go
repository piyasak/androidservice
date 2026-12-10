// Package entitlement verifies Ed25519-signed license entitlements and exposes plan limits (PRD F14).
// No payment provider is integrated; entitlements are issued offline with cmd/licensectl.
package entitlement

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Payload is the signed document.
type Payload struct {
	TenantID          string    `json:"tenant_id"`
	Plan              string    `json:"plan"`
	MaxDevices        int       `json:"max_devices"`
	MaxConcurrentRuns int       `json:"max_concurrent_runs"`
	MaxWorkers        int       `json:"max_workers"`
	Features          []string  `json:"features"`
	ValidFrom         time.Time `json:"valid_from"`
	ValidUntil        time.Time `json:"valid_until"`
	Issuer            string    `json:"issuer"`
}

// Signed is the transport form: base64 payload JSON + base64 signature + key id.
type Signed struct {
	KeyID     string `json:"key_id"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// Limits are what the server enforces.
type Limits struct {
	Plan              string    `json:"plan"`
	MaxDevices        int       `json:"max_devices"`
	MaxConcurrentRuns int       `json:"max_concurrent_runs"`
	MaxWorkers        int       `json:"max_workers"`
	Features          []string  `json:"features"`
	ValidUntil        time.Time `json:"valid_until,omitempty"`
	Source            string    `json:"source"` // community-default | entitlement
}

// Community is the default when no valid entitlement exists.
var Community = Limits{Plan: "community", MaxDevices: 10, MaxConcurrentRuns: 2, MaxWorkers: 2, Features: []string{}, Source: "community-default"}

// HasFeature reports whether a feature flag is enabled.
func (l Limits) HasFeature(f string) bool {
	for _, x := range l.Features {
		if x == f {
			return true
		}
	}
	return false
}

// Sign creates a Signed entitlement (used by licensectl and tests).
func Sign(keyID string, priv ed25519.PrivateKey, p Payload) (Signed, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return Signed{}, err
	}
	return Signed{KeyID: keyID, Payload: base64.StdEncoding.EncodeToString(b),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))}, nil
}

// Verifier holds trusted public keys.
type Verifier struct{ Keys map[string]ed25519.PublicKey }

// NewVerifier parses keyid -> base64 public keys.
func NewVerifier(keys map[string]string) (*Verifier, error) {
	v := &Verifier{Keys: map[string]ed25519.PublicKey{}}
	for id, b64 := range keys {
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("entitlement key %s: invalid ed25519 public key", id)
		}
		v.Keys[id] = b
	}
	return v, nil
}

// Verify checks signature, tenant binding and validity window.
func (v *Verifier) Verify(s Signed, tenantID string, now time.Time) (Payload, error) {
	var p Payload
	pub, ok := v.Keys[s.KeyID]
	if !ok {
		return p, errors.New("unknown entitlement signing key")
	}
	b, err1 := base64.StdEncoding.DecodeString(s.Payload)
	sig, err2 := base64.StdEncoding.DecodeString(s.Signature)
	if err1 != nil || err2 != nil {
		return p, errors.New("malformed entitlement")
	}
	if !ed25519.Verify(pub, b, sig) {
		return p, errors.New("entitlement signature invalid")
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, errors.New("malformed entitlement payload")
	}
	if p.TenantID != tenantID {
		return p, errors.New("entitlement issued for a different tenant")
	}
	if now.Before(p.ValidFrom) || now.After(p.ValidUntil) {
		return p, errors.New("entitlement not valid at this time")
	}
	if p.MaxDevices < 0 || p.MaxConcurrentRuns < 0 || p.MaxWorkers < 0 {
		return p, errors.New("entitlement limits invalid")
	}
	return p, nil
}

// LimitsOf converts a verified payload.
func LimitsOf(p Payload) Limits {
	return Limits{Plan: p.Plan, MaxDevices: p.MaxDevices, MaxConcurrentRuns: p.MaxConcurrentRuns, MaxWorkers: p.MaxWorkers,
		Features: p.Features, ValidUntil: p.ValidUntil, Source: "entitlement"}
}
