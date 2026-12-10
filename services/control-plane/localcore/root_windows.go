//go:build windows

package localcore

// checkNotRoot is a no-op on Windows: pg_ctl drops administrator privileges itself.
func checkNotRoot() error { return nil }
