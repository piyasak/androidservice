//go:build !darwin

package avd

import "errors"

// cloneFile is unavailable off macOS; the caller falls back to a plain copy.
func cloneFile(src, dst string) error { return errors.New("clonefile not supported") }
