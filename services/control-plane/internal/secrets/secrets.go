// Package secrets encrypts workflow secrets at rest with AES-256-GCM. Values are bound to tenant and name
// through additional authenticated data so ciphertext cannot be moved between tenants.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// Box encrypts and decrypts secret values.
type Box struct{ aead cipher.AEAD }

// New creates a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("secrets key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &Box{aead: g}, nil
}

func aad(tenantID, name string) []byte { return []byte(tenantID + "/" + name) }

// Seal encrypts value.
func (b *Box) Seal(tenantID, name string, value []byte) (ciphertext, nonce []byte, err error) {
	nonce = make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return b.aead.Seal(nil, nonce, value, aad(tenantID, name)), nonce, nil
}

// Open decrypts.
func (b *Box) Open(tenantID, name string, ciphertext, nonce []byte) ([]byte, error) {
	return b.aead.Open(nil, nonce, ciphertext, aad(tenantID, name))
}
