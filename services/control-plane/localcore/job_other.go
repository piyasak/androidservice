//go:build !windows

package localcore

// tieChildrenToProcess is Windows-only. On macOS and Linux a server left by a killed app is stopped at the
// next launch (stopStale).
func tieChildrenToProcess() error { return nil }
