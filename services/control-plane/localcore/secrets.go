package localcore

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// localSecrets are generated on first launch and stored in the data directory with owner-only permissions.
//
// Phase 1 limitation (tracked in ADR 0006 and PROGRESS.md): the file is protected by file permissions only.
// Moving these keys into the macOS Keychain / Windows Credential Manager (DPAPI) is required before release.
type localSecrets struct {
	JWTSecret       string `json:"jwt_secret"`  // hex, 32 bytes
	SecretsKey      string `json:"secrets_key"` // base64, 32 bytes (AES-256-GCM for secret_refs)
	PGSuperPassword string `json:"pg_super_password"`
	PGAppPassword   string `json:"pg_app_password"`
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return hex.EncodeToString(b)
}

func loadOrCreateSecrets(dir string) (*localSecrets, error) {
	p := filepath.Join(dir, "local-secrets.json")
	if b, err := os.ReadFile(p); err == nil {
		var s localSecrets
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if err := s.valid(); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		return &s, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	s := &localSecrets{JWTSecret: randHex(32), SecretsKey: base64.StdEncoding.EncodeToString(key),
		PGSuperPassword: randHex(24), PGAppPassword: randHex(24)}
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, p); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *localSecrets) valid() error {
	if len(s.JWTSecret) < 32 || s.PGSuperPassword == "" || s.PGAppPassword == "" {
		return errors.New("incomplete local secrets")
	}
	if k, err := base64.StdEncoding.DecodeString(s.SecretsKey); err != nil || len(k) != 32 {
		return errors.New("invalid secrets key")
	}
	return nil
}
