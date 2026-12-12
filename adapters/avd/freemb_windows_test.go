//go:build windows

package avd

import "testing"

// freeMB is not measured on Windows yet (phase 2b); the disk figures read 0 there.
func freeMB(t *testing.T, dir string) int64 { return 0 }
