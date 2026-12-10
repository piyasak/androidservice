// Package artifacts stores binary artifacts (screenshots, APKs) on the local filesystem. The interface allows
// an S3-compatible backend; only the filesystem backend is implemented and tested.
package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// Store persists artifact bytes by key.
type Store interface {
	Put(key string, r io.Reader, maxBytes int64) (size int64, sha string, err error)
	Open(key string) (io.ReadCloser, error)
	Delete(key string) error
}

// FS is a filesystem store rooted at Dir.
type FS struct{ Dir string }

var reKey = regexp.MustCompile(`^[a-f0-9-]{36}/[a-f0-9-]{36}$`)

// ErrTooLarge when the payload exceeds the limit.
var ErrTooLarge = errors.New("artifact too large")

func (f *FS) path(key string) (string, error) {
	if !reKey.MatchString(key) {
		return "", fmt.Errorf("invalid artifact key")
	}
	return filepath.Join(f.Dir, filepath.FromSlash(key)), nil
}

// Key builds the storage key tenant/artifact.
func Key(tenantID, artifactID string) string { return tenantID + "/" + artifactID }

func (f *FS) Put(key string, r io.Reader, maxBytes int64) (int64, string, error) {
	p, err := f.path(key)
	if err != nil {
		return 0, "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return 0, "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".upload-*")
	if err != nil {
		return 0, "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, maxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, "", err
	}
	if n > maxBytes {
		return 0, "", ErrTooLarge
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func (f *FS) Open(key string) (io.ReadCloser, error) {
	p, err := f.path(key)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (f *FS) Delete(key string) error {
	p, err := f.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
